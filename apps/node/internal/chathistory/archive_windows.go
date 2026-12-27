package chathistory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

const (
	headName           = "committed.v1"
	maxHeadBytes       = 8 << 10
	maxSealedBytes     = MaxArchiveBytes + 64<<10
	deleteReserveBytes = 1024
)

var (
	errMissing = errors.New("chat history file absent")
	replicas   = [2][2]string{{"slot-0-a.v1", "slot-0-b.v1"}, {"slot-1-a.v1", "slot-1-b.v1"}}
)

type commitHead struct {
	Format     int
	Epoch      string
	Generation uint64
	Digest     [sha256.Size]byte
}

func accountDirName(account [sha256.Size]byte) string {
	return hex.EncodeToString(account[:])
}

func (s *Store) use(ctx context.Context, action func(*archive) (bool, error)) error {
	return s.withLock(ctx, func(dir privateDir) error {
		head, a, err := s.load(dir)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		changed, err := action(a)
		if err != nil || !changed {
			return err
		}
		return s.commit(ctx, dir, head, a)
	})
}

func (s *Store) load(dir privateDir) (commitHead, *archive, error) {
	var head commitHead
	if err := dir.remove(stageName); err != nil {
		return head, nil, err
	}
	encrypted, err := dir.read(headName, maxHeadBytes)
	if errors.Is(err, errMissing) {
		// An archive without its authority is never recovered from a slot.
		for _, pair := range replicas {
			for _, file := range pair {
				exists, err := dir.exists(file)
				if err != nil {
					return head, nil, err
				}
				if exists {
					return head, nil, ErrCorrupt
				}
			}
		}
		return head, &archive{Format: diskFormat, Buckets: map[Assistant]*assistantArchive{}}, nil
	}
	if err != nil {
		return head, nil, err
	}
	data, err := s.crypt(false, true, encrypted)
	if err != nil {
		return head, nil, err
	}
	defer clear(data)
	if json.Unmarshal(data, &head) != nil {
		return head, nil, ErrCorrupt
	}
	if head.Format != diskFormat {
		return head, nil, ErrFormat
	}
	if !epochID.MatchString(head.Epoch) || head.Generation > 4*MaxOperationsPerAssistant ||
		(head.Generation == 0) != (head.Digest == [sha256.Size]byte{}) {
		return head, nil, ErrCorrupt
	}
	if head.Generation == 0 {
		if err := removeSlots(dir, -1); err != nil {
			return head, nil, err
		}
		return head, &archive{Format: diskFormat, Epoch: head.Epoch, Buckets: map[Assistant]*assistantArchive{}}, nil
	}

	slot := int(head.Generation % 2)
	names := replicas[slot]
	var good []byte
	repair := ""
	for _, name := range names {
		sealed, err := dir.read(name, maxSealedBytes)
		if err != nil && !errors.Is(err, ErrCorrupt) && !errors.Is(err, errMissing) {
			return head, nil, err
		}
		if err != nil || sha256.Sum256(sealed) != head.Digest {
			repair = name
			continue
		}
		good = sealed
	}
	if good == nil {
		return head, nil, ErrCorrupt
	}
	plain, err := s.crypt(false, false, good)
	if err != nil {
		return head, nil, err
	}
	defer clear(plain)
	var a archive
	if json.Unmarshal(plain, &a) != nil {
		return head, nil, ErrCorrupt
	}
	if a.Format != diskFormat {
		return head, nil, ErrFormat
	}
	if a.Epoch != head.Epoch || !a.valid(head.Generation) {
		return head, nil, ErrCorrupt
	}
	if repair != "" {
		if err := dir.replace(repair, good); err != nil {
			return head, nil, err
		}
	}
	if err := removeSlots(dir, slot); err != nil {
		return head, nil, err
	}
	return head, &a, nil
}

func (s *Store) commit(ctx context.Context, dir privateDir, head commitHead, a *archive) error {
	initial := head.Format == 0
	if initial {
		epoch, err := randomID()
		if err != nil {
			return err
		}
		a.Epoch = epoch
		head = commitHead{Format: diskFormat, Epoch: epoch}
	}
	plain, err := json.Marshal(a)
	if err != nil {
		return ErrUnavailable
	}
	defer clear(plain)
	// Keep both a receipt slot and serialization space available for each
	// live conversation's eventual deletion.
	if len(plain)+a.liveCount()*deleteReserveBytes > MaxArchiveBytes {
		return ErrLimit
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if initial {
		// Establish a durable empty baseline before the first staged pair.
		if err := s.writeHead(dir, head); err != nil {
			return err
		}
	}
	sealed, err := s.crypt(true, false, plain)
	if err != nil {
		return err
	}
	head.Generation++
	head.Digest = sha256.Sum256(sealed)
	slot := int(head.Generation % 2)
	for _, name := range replicas[slot] {
		if err := dir.replace(name, sealed); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// This atomic replacement is the only commit point. Old generations
	// and uncommitted candidates never supply recovery data.
	if err := s.writeHead(dir, head); err != nil {
		return err
	}
	return removeSlots(dir, slot)
}

func (s *Store) writeHead(dir privateDir, head commitHead) error {
	plain, err := json.Marshal(head)
	if err != nil {
		return ErrUnavailable
	}
	defer clear(plain)
	sealed, err := s.crypt(true, true, plain)
	if err != nil {
		return err
	}
	return dir.replace(headName, sealed)
}

func (s *Store) clear(ctx context.Context) error {
	return s.withLock(ctx, func(dir privateDir) error {
		for _, pair := range replicas {
			for _, file := range pair {
				if _, err := dir.exists(file); err != nil {
					return err
				}
			}
		}
		if err := dir.remove(stageName); err != nil {
			return err
		}
		epoch, err := randomID()
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Publish the empty epoch before unlinking any copies. A restart
		// after this point can only complete the deletion.
		if err := s.writeHead(dir, commitHead{Format: diskFormat, Epoch: epoch}); err != nil {
			return err
		}
		return removeSlots(dir, -1)
	})
}

func removeSlots(dir privateDir, keep int) error {
	for slot, pair := range replicas {
		if slot == keep {
			continue
		}
		for _, name := range pair {
			if err := dir.remove(name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *archive) liveCount() int {
	count := 0
	for _, b := range a.Buckets {
		count += len(b.Conversations)
	}
	return count
}

func (a *archive) valid(generation uint64) bool {
	if a.Buckets == nil || len(a.Buckets) > 4 {
		return false
	}
	var receipts uint64
	for assistant, b := range a.Buckets {
		if !assistant.valid() || b == nil || b.Conversations == nil || b.Receipts == nil ||
			b.Revision == 0 || b.Revision != uint64(len(b.Receipts)) ||
			len(b.Conversations) > MaxConversationsPerAssistant ||
			len(b.Receipts)+len(b.Conversations) > MaxOperationsPerAssistant {
			return false
		}
		receipts += b.Revision
		for id, item := range b.Conversations {
			if item == nil || id != item.Summary.ID || !validSummary(item.Summary, assistant) ||
				item.Summary.Title == "" || item.Summary.MessageCount != len(item.Messages) {
				return false
			}
			last := item.Summary.CreatedAt
			for i, m := range item.Messages {
				if m.Sequence != i+1 || m.ID != messageID(id, i+1) || !validMessage(m.Role, m.Content) ||
					m.CreatedAt.Before(last) || m.CreatedAt.After(item.Summary.UpdatedAt) {
					return false
				}
				last = m.CreatedAt
			}
		}
		for id, r := range b.Receipts {
			if !opaqueID.MatchString(id) || !validSummary(r.Result.Conversation, assistant) {
				return false
			}
		}
	}
	return generation == receipts
}

func validSummary(c Conversation, assistant Assistant) bool {
	if !opaqueID.MatchString(c.ID) || c.Assistant != assistant || c.Version == 0 || c.Version > MaxVersion {
		return false
	}
	if c.Title == "" { // deletion receipt
		return c.Version > 1 && c.CreatedAt.IsZero() && c.UpdatedAt.IsZero() && c.MessageCount == 0
	}
	return validText(c.Title, MaxTitleBytes) && !c.CreatedAt.IsZero() && !c.UpdatedAt.Before(c.CreatedAt) &&
		c.MessageCount >= 0 && c.MessageCount <= MaxMessagesPerConversation
}

type dataBlob struct {
	size uint32
	data *byte
}

type dpapi struct {
	protect   *syscall.LazyProc
	unprotect *syscall.LazyProc
}

var loadDPAPI = sync.OnceValues(func() (dpapi, error) {
	lib, err := systemLibrary("crypt32.dll")
	if err != nil {
		return dpapi{}, err
	}
	p := dpapi{lib.NewProc("CryptProtectData"), lib.NewProc("CryptUnprotectData")}
	if p.protect.Find() != nil || p.unprotect.Find() != nil {
		return dpapi{}, ErrUnavailable
	}
	return p, nil
})

func (s *Store) crypt(seal, head bool, data []byte) ([]byte, error) {
	api, err := loadDPAPI()
	if err != nil {
		return nil, err
	}
	tag := byte(0)
	plainLimit, sealedLimit := MaxArchiveBytes, maxSealedBytes
	if head {
		tag = 1
		plainLimit, sealedLimit = maxHeadBytes/2, maxHeadBytes
	}
	key := sha256.Sum256(append(s.account[:len(s.account):len(s.account)], tag))
	proc, inLimit, outLimit, failure := api.unprotect, sealedLimit, plainLimit, ErrCorrupt
	if seal {
		proc, inLimit, outLimit, failure = api.protect, plainLimit, sealedLimit, ErrUnavailable
	}
	if len(data) == 0 || len(data) > inLimit {
		return nil, failure
	}
	in := dataBlob{uint32(len(data)), &data[0]}
	entropy := dataBlob{uint32(len(key)), &key[0]}
	var out dataBlob
	// CRYPTPROTECT_UI_FORBIDDEN. Machine-wide protection is never enabled.
	ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&in)), 0, uintptr(unsafe.Pointer(&entropy)), 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	runtime.KeepAlive(data)
	runtime.KeepAlive(key)
	if out.data != nil {
		defer freeLocal.Call(uintptr(unsafe.Pointer(out.data)))
	}
	if ok == 0 || out.data == nil || out.size == 0 || out.size > uint32(outLimit) {
		return nil, failure
	}
	bytes := unsafe.Slice(out.data, int(out.size))
	owned := append([]byte(nil), bytes...)
	if !seal {
		clear(bytes)
	}
	return owned, nil
}
