package chathistory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var (
	ctx      = context.Background()
	accountA = "cha_" + strings.Repeat("a", 64)
	accountB = "cha_" + strings.Repeat("b", 64)
)

const syntheticTitle = "合成标题-Synthetic-Title"
const syntheticBody = "合成正文-Synthetic-Message"

func mustOpen(t *testing.T, base, account string) *Store {
	t.Helper()
	s, err := OpenIn(ctx, base, account)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func checkErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("error = %v, want %v", got, want)
	}
}

func create(t *testing.T, s *Store, assistant Assistant, id, title string) WriteResult {
	t.Helper()
	got, err := s.Create(ctx, assistant, Mutation{OperationID: id}, title)
	checkErr(t, err, nil)
	return got
}

func appendExample(t *testing.T, s *Store, id string, m Mutation) WriteResult {
	t.Helper()
	got, err := s.Append(ctx, GPT, id, m, []NewMessage{{User, syntheticBody}, {AssistantReply, "合成回复"}})
	checkErr(t, err, nil)
	return got
}

func current(t *testing.T, s *Store) (commitHead, [2][]byte) {
	t.Helper()
	var head commitHead
	var sealed [2][]byte
	checkErr(t, s.withLock(ctx, func(d privateDir) error {
		var err error
		head, _, err = s.load(d)
		if err != nil {
			return err
		}
		for i, name := range replicas[head.Generation%2] {
			sealed[i], err = d.read(name, maxSealedBytes)
			if err != nil {
				return err
			}
		}
		return nil
	}), nil)
	return head, sealed
}

func storePath(s *Store, name string) string {
	return filepath.Join(s.base, archiveFolder, accountDirName(s.account), name)
}

func corrupt(t *testing.T, s *Store, name string) {
	t.Helper()
	if err := os.WriteFile(storePath(s, name), []byte("synthetic-damage"), 0600); err != nil {
		t.Fatal("cannot prepare a damaged synthetic archive")
	}
}

func TestWindowsDPAPIReopenIsolationAndReplay(t *testing.T) {
	base := t.TempDir()
	s := mustOpen(t, base, accountA)
	b := mustOpen(t, base, accountB)
	created := create(t, s, GPT, "op_create", syntheticTitle)
	if created.Version != 1 || created.Assistant != GPT {
		t.Fatal("invalid create receipt")
	}
	claude := create(t, s, Claude, "op_create", "合成 Claude")
	if claude.ID == created.ID {
		t.Fatal("conversation IDs collided")
	}
	other := create(t, b, GPT, "op_create", "合成账号 B")
	m := Mutation{"op_append", 1}
	appended := appendExample(t, s, created.ID, m)
	renamed, err := s.Rename(ctx, GPT, created.ID, Mutation{"op_rename", 2}, "改名后的合成标题")
	checkErr(t, err, nil)
	if renamed.Version != 3 {
		t.Fatal("rename did not advance version")
	}
	_, err = s.Rename(ctx, GPT, created.ID, Mutation{"stale_version", 2}, "冲突标题")
	checkErr(t, err, ErrConflict)
	_, err = s.Append(ctx, GPT, created.ID, m, []NewMessage{{User, "different input"}})
	checkErr(t, err, ErrOperationConflict)

	// Fresh instances only use the stable Core identity. There is no
	// credential or edition input to the storage API.
	reopened := mustOpen(t, base, accountA)
	if replay := appendExample(t, reopened, created.ID, m); replay != appended {
		t.Fatal("retry did not return exactly its committed receipt")
	}
	if replay := create(t, reopened, GPT, "op_create", syntheticTitle); replay != created {
		t.Fatal("create replay changed after reopen")
	}
	got, err := reopened.Get(ctx, GPT, created.ID, Page{})
	checkErr(t, err, nil)
	if got.Conversation != renamed.Conversation || len(got.Messages) != 2 ||
		got.Messages[0].Content != syntheticBody || got.Messages[0].ID == got.Messages[1].ID {
		t.Fatal("unexpected message or summary after reopen")
	}
	_, err = reopened.Get(ctx, Claude, created.ID, Page{})
	checkErr(t, err, ErrNotFound)
	_, err = reopened.Get(ctx, GPT, claude.ID, Page{})
	checkErr(t, err, ErrNotFound)
	_, err = b.Get(ctx, GPT, created.ID, Page{})
	checkErr(t, err, ErrNotFound)
	_, err = reopened.Get(ctx, GPT, other.ID, Page{})
	checkErr(t, err, ErrNotFound)

	head, copies := current(t, reopened)
	commitBytes, err := os.ReadFile(storePath(s, headName))
	checkErr(t, err, nil)
	for _, protected := range [][]byte{copies[0], copies[1], commitBytes} {
		for _, marker := range []string{syntheticTitle, syntheticBody, renamed.Title, created.ID, accountA} {
			if bytes.Contains(protected, []byte(marker)) {
				t.Fatal("private data found outside DPAPI")
			}
		}
	}
	if sha256.Sum256(copies[0]) != head.Digest || !bytes.Equal(copies[0], copies[1]) {
		t.Fatal("replicas do not match the committed ciphertext digest")
	}
	plain, err := reopened.crypt(false, false, copies[0])
	checkErr(t, err, nil)
	if !bytes.Contains(plain, []byte(syntheticBody)) || !bytes.Contains(plain, []byte(renamed.Title)) {
		t.Fatal("DPAPI did not recover the full archive")
	}
	_, err = b.crypt(false, false, copies[0])
	checkErr(t, err, ErrCorrupt)
	_, err = s.crypt(false, true, copies[0])
	checkErr(t, err, ErrCorrupt)
}

func TestPaginationAndBoundaries(t *testing.T) {
	if _, err := Open(ctx, "nkey_not_an_account"); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted a malformed storage identity")
	}
	s := mustOpen(t, t.TempDir(), accountA)
	old := create(t, s, GPT, "one", "一")
	newer := create(t, s, GPT, "two", "")
	if newer.Title == "" {
		t.Fatal("empty default title")
	}
	_, err := s.Create(ctx, GPT, Mutation{"two", 0}, newer.Title)
	checkErr(t, err, ErrOperationConflict)
	list, err := s.List(ctx, GPT, Page{Limit: 1})
	checkErr(t, err, nil)
	if len(list.Items) != 1 || list.Items[0].ID != newer.ID || list.NextCursor == "" {
		t.Fatal("invalid list first page")
	}
	next, err := s.List(ctx, GPT, Page{Limit: 1, Cursor: list.NextCursor})
	checkErr(t, err, nil)
	if len(next.Items) != 1 || next.Items[0].ID != old.ID || next.NextCursor != "" {
		t.Fatal("invalid list last page")
	}
	_, err = s.List(ctx, General, Page{Limit: 1, Cursor: list.NextCursor})
	checkErr(t, err, ErrStaleCursor)
	_, err = s.List(ctx, GPT, Page{Limit: 51})
	checkErr(t, err, ErrInvalid)
	_, err = s.List(ctx, GPT, Page{Cursor: "../"})
	checkErr(t, err, ErrInvalidCursor)
	_, err = s.Get(ctx, GPT, `C:\synthetic`, Page{})
	checkErr(t, err, ErrInvalid)
	_, err = s.Get(ctx, GPT, old.ID, Page{Limit: 21})
	checkErr(t, err, ErrInvalid)
	_, err = s.Create(ctx, Assistant("other"), Mutation{"bad", 0}, "title")
	checkErr(t, err, ErrInvalid)
	_, err = s.Create(ctx, GPT, Mutation{"bad", 0}, strings.Repeat("汉", 81))
	checkErr(t, err, ErrInvalid)
	_, err = s.Append(ctx, GPT, old.ID, Mutation{"bad", 1}, []NewMessage{{User, strings.Repeat("x", MaxMessageBytes+1)}})
	checkErr(t, err, ErrInvalid)
	_, err = s.Append(ctx, GPT, old.ID, Mutation{"bad", 1}, []NewMessage{{User, "\x00payload"}})
	checkErr(t, err, ErrInvalid)

	appendExample(t, s, old.ID, Mutation{"three", 1})
	first, err := s.Get(ctx, GPT, old.ID, Page{Limit: 1})
	checkErr(t, err, nil)
	last, err := s.Get(ctx, GPT, old.ID, Page{Limit: 1, Cursor: first.NextCursor})
	checkErr(t, err, nil)
	if len(first.Messages) != 1 || first.Messages[0].Sequence != 1 ||
		len(last.Messages) != 1 || last.Messages[0].Sequence != 2 || last.NextCursor != "" {
		t.Fatal("message pages were not in append order")
	}
	_, err = s.List(ctx, GPT, Page{Cursor: first.NextCursor})
	checkErr(t, err, ErrStaleCursor)
	_, err = s.List(ctx, GPT, Page{Cursor: list.NextCursor})
	checkErr(t, err, ErrStaleCursor)
	_, err = s.Get(ctx, GPT, newer.ID, Page{Cursor: first.NextCursor})
	checkErr(t, err, ErrStaleCursor)
	_, err = s.Rename(ctx, GPT, old.ID, Mutation{"four", 2}, "新")
	checkErr(t, err, nil)
	_, err = s.Get(ctx, GPT, old.ID, Page{Cursor: first.NextCursor})
	checkErr(t, err, ErrStaleCursor)
}

func TestFailedPublicationLeavesOldVersionAndAllowsRetry(t *testing.T) {
	s := mustOpen(t, t.TempDir(), accountA)
	created := create(t, s, GPT, "create", syntheticTitle)
	// A read handle deliberately excludes SHARE_DELETE, so the real Windows
	// rename at the commit point fails after both new snapshots were staged.
	p, err := widePath(storePath(s, headName))
	checkErr(t, err, nil)
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
	checkErr(t, err, nil)
	_, appendErr := s.Append(ctx, GPT, created.ID, Mutation{"retry", 1}, []NewMessage{{User, syntheticBody}})
	checkErr(t, syscall.CloseHandle(h), nil)
	checkErr(t, appendErr, ErrUnavailable)
	for _, name := range replicas[0] {
		if _, err := os.Stat(storePath(s, name)); err != nil {
			t.Fatal("failure did not occur after staging both next-generation files")
		}
	}
	reopened := mustOpen(t, s.base, accountA)
	before, err := reopened.Get(ctx, GPT, created.ID, Page{})
	checkErr(t, err, nil)
	if before.Conversation.Version != 1 || len(before.Messages) != 0 {
		t.Fatal("uncommitted messages became visible")
	}
	committed, err := reopened.Append(ctx, GPT, created.ID, Mutation{"retry", 1}, []NewMessage{{User, syntheticBody}})
	checkErr(t, err, nil)
	if committed.Version != 2 {
		t.Fatal("retry did not commit the next version")
	}
}

func TestInterruptedWriterReleasesLockAndDiscardsStaging(t *testing.T) {
	s := mustOpen(t, t.TempDir(), accountA)
	created := create(t, s, GPT, "create", syntheticTitle)
	out, err := child(s.base, "interrupt", created.ID).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("child did not exit after writing staging files: %v\n%s", err, out)
	}
	if _, err := os.Stat(storePath(s, stageName)); err != nil {
		t.Fatal("child did not leave the staged ciphertext")
	}
	reopened := mustOpen(t, s.base, accountA)
	got, err := reopened.Get(ctx, GPT, created.ID, Page{})
	checkErr(t, err, nil)
	if got.Conversation.Version != 1 {
		t.Fatal("interrupted writer changed the committed version")
	}
	for _, name := range []string{stageName, replicas[0][0], replicas[0][1]} {
		if _, err := os.Stat(storePath(s, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("uncommitted files were retained after recovery")
		}
	}
}

func TestDeletionRecoveryAndIndependentClear(t *testing.T) {
	s := mustOpen(t, t.TempDir(), accountA)
	b := mustOpen(t, s.base, accountB)
	create(t, b, GPT, "create", "other account")
	created := create(t, s, GPT, "create", syntheticTitle)
	appendExample(t, s, created.ID, Mutation{"append", 1})
	oldHead, oldCopies := current(t, s)
	deletion := Mutation{"delete", 2}
	deleted, err := s.Delete(ctx, GPT, created.ID, deletion)
	checkErr(t, err, nil)
	head, good := current(t, s)
	putOldCopies(t, s, oldHead, oldCopies)

	// Damage one current copy with the older slot still present, as if the
	// process stopped after publishing the deletion and before removing it.
	corrupt(t, s, replicas[head.Generation%2][0])
	reopened := mustOpen(t, s.base, accountA)
	_, err = reopened.Get(ctx, GPT, created.ID, Page{})
	checkErr(t, err, ErrNotFound)
	page, err := reopened.List(ctx, GPT, Page{})
	checkErr(t, err, nil)
	if len(page.Items) != 0 {
		t.Fatal("deletion recovery revived a conversation")
	}
	_, matching := current(t, reopened)
	if !bytes.Equal(matching[0], good[1]) {
		t.Fatal("recovery did not restore the same committed deletion")
	}
	replayed, err := reopened.Delete(ctx, GPT, created.ID, deletion)
	checkErr(t, err, nil)
	if replayed != deleted || create(t, reopened, GPT, "create", syntheticTitle) != created {
		t.Fatal("replays changed after deletion")
	}
	_, err = reopened.Get(ctx, GPT, created.ID, Page{})
	checkErr(t, err, ErrNotFound)
	plain, err := s.crypt(false, false, good[0])
	checkErr(t, err, nil)
	if bytes.Contains(plain, []byte(syntheticBody)) {
		t.Fatal("deleted message body was retained in the committed archive")
	}

	putOldCopies(t, s, oldHead, oldCopies)
	for _, name := range replicas[head.Generation%2] {
		corrupt(t, s, name)
	}
	_, err = OpenIn(ctx, s.base, accountA)
	checkErr(t, err, ErrCorrupt)
	corrupt(t, s, headName)
	_, err = OpenIn(ctx, s.base, accountA)
	checkErr(t, err, ErrCorrupt)
	checkErr(t, s.clear(ctx), nil)
	putOldCopies(t, s, oldHead, oldCopies)
	reopened = mustOpen(t, s.base, accountA)
	page, err = reopened.List(ctx, GPT, Page{})
	checkErr(t, err, nil)
	if len(page.Items) != 0 {
		t.Fatal("clear left account history visible")
	}
	for _, slot := range replicas {
		for _, name := range slot {
			if _, err := os.Stat(storePath(s, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("clear left a snapshot")
			}
		}
	}
	bPage, err := b.List(ctx, GPT, Page{})
	checkErr(t, err, nil)
	if len(bPage.Items) != 1 {
		t.Fatal("clear affected another account")
	}
	if fresh := create(t, reopened, GPT, "create", syntheticTitle); fresh.ID == created.ID {
		t.Fatal("clear retained prior idempotency records")
	}
}

func putOldCopies(t *testing.T, s *Store, head commitHead, copies [2][]byte) {
	t.Helper()
	checkErr(t, s.withLock(ctx, func(d privateDir) error {
		for i, name := range replicas[head.Generation%2] {
			if err := d.replace(name, copies[i]); err != nil {
				return err
			}
		}
		return nil
	}), nil)
}

func TestMissingHeadAndUnknownFormatFailClosed(t *testing.T) {
	s := mustOpen(t, t.TempDir(), accountA)
	create(t, s, GPT, "create", syntheticTitle)
	checkErr(t, s.withLock(ctx, func(d privateDir) error { return d.remove(headName) }), nil)
	_, err := OpenIn(ctx, s.base, accountA)
	checkErr(t, err, ErrCorrupt)
	epoch, err := randomID()
	checkErr(t, err, nil)
	checkErr(t, s.withLock(ctx, func(d privateDir) error {
		return s.writeHead(d, commitHead{Format: diskFormat + 1, Epoch: epoch})
	}), nil)
	_, err = OpenIn(ctx, s.base, accountA)
	checkErr(t, err, ErrFormat)
	checkErr(t, s.clear(ctx), nil)
	_ = mustOpen(t, s.base, accountA)
}

func TestRejectHardLinksReparsePointsAndUnprotectedACL(t *testing.T) {
	t.Run("hard link", func(t *testing.T) {
		s := mustOpen(t, t.TempDir(), accountA)
		create(t, s, GPT, "create", syntheticTitle)
		link, err := widePath(filepath.Join(s.base, "synthetic-link"))
		checkErr(t, err, nil)
		target, err := widePath(storePath(s, headName))
		checkErr(t, err, nil)
		checkErr(t, syscall.CreateHardLink(link, target, 0), nil)
		_, err = OpenIn(ctx, s.base, accountA)
		checkErr(t, err, ErrUnsafe)
		checkErr(t, s.clear(ctx), ErrUnsafe)
		checkErr(t, syscall.DeleteFile(link), nil)
		_ = mustOpen(t, s.base, accountA)
	})
	t.Run("reparse ancestor", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "untouched")
		checkErr(t, os.Mkdir(outside, 0700), nil)
		link := filepath.Join(base, "junction")
		makeJunction(t, link, outside)
		_, err := OpenIn(ctx, link, accountA)
		checkErr(t, err, ErrUnsafe)
		children, err := os.ReadDir(outside)
		checkErr(t, err, nil)
		if len(children) != 0 {
			t.Fatal("storage followed the junction")
		}
	})
	t.Run("archive directory ACL", func(t *testing.T) {
		base := t.TempDir()
		checkErr(t, os.Mkdir(filepath.Join(base, archiveFolder), 0700), nil)
		_, err := OpenIn(ctx, base, accountA)
		checkErr(t, err, ErrUnsafe)
	})
}

func makeJunction(t *testing.T, link, target string) {
	t.Helper()
	checkErr(t, os.Mkdir(link, 0700), nil)
	p, err := widePath(link)
	checkErr(t, err, nil)
	t.Cleanup(func() { _ = syscall.RemoveDirectory(p) })
	h, err := syscall.CreateFile(p, syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	checkErr(t, err, nil)
	defer syscall.CloseHandle(h)
	sub, err := syscall.UTF16FromString(`\??\` + target)
	checkErr(t, err, nil)
	printName, err := syscall.UTF16FromString(target)
	checkErr(t, err, nil)
	buf := make([]byte, 16+2*(len(sub)+len(printName)))
	binary.LittleEndian.PutUint32(buf, 0xa0000003) // IO_REPARSE_TAG_MOUNT_POINT
	binary.LittleEndian.PutUint16(buf[4:], uint16(len(buf)-8))
	binary.LittleEndian.PutUint16(buf[10:], uint16(2*(len(sub)-1)))
	binary.LittleEndian.PutUint16(buf[12:], uint16(2*len(sub)))
	binary.LittleEndian.PutUint16(buf[14:], uint16(2*(len(printName)-1)))
	for i, ch := range append(sub, printName...) {
		binary.LittleEndian.PutUint16(buf[16+2*i:], ch)
	}
	var n uint32
	checkErr(t, syscall.DeviceIoControl(h, 0x900a4, &buf[0], uint32(len(buf)), nil, 0, &n, nil), nil)
}

func TestConcurrentProcessesAndVersionCheck(t *testing.T) {
	s := mustOpen(t, t.TempDir(), accountA)
	created := create(t, s, GPT, "create", syntheticTitle)
	checkErr(t, s.withLock(ctx, func(privateDir) error {
		out, err := child(s.base, "blocked", created.ID).CombinedOutput()
		if err != nil {
			t.Fatalf("child did not observe lock: %v\n%s", err, out)
		}
		return nil
	}), nil)

	cmds := [2]*exec.Cmd{child(s.base, "writer1", created.ID), child(s.base, "writer2", created.ID)}
	var outputs [2]bytes.Buffer
	for i, cmd := range cmds {
		cmd.Stdout, cmd.Stderr = &outputs[i], &outputs[i]
		checkErr(t, cmd.Start(), nil)
	}
	wins, conflicts := 0, 0
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("child writer failure: %v\n%s", err, outputs[i].String())
		}
		if strings.Contains(outputs[i].String(), "committed-writer") {
			wins++
		}
		if strings.Contains(outputs[i].String(), "version-conflict-writer") {
			conflicts++
		}
	}
	got, err := s.Get(ctx, GPT, created.ID, Page{})
	checkErr(t, err, nil)
	if wins != 1 || conflicts != 1 || got.Conversation.Version != 2 || len(got.Messages) != 1 {
		t.Fatal("multi-process writers did not produce one commit and one conflict")
	}
}

func child(base, mode, id string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestStorageChildProcess$")
	cmd.Env = append(os.Environ(), "AETHER_CHAT_TEST_CHILD="+mode, "AETHER_CHAT_TEST_BASE="+base, "AETHER_CHAT_TEST_CONVERSATION="+id)
	return cmd
}

func TestWindowsDPAPILongChineseHistoryAfterProcessRestart(t *testing.T) {
	base := t.TempDir()
	for _, phase := range []string{"restart-legacy", "restart-write", "restart-read"} {
		if out, err := child(base, phase, "").CombinedOutput(); err != nil {
			t.Fatalf("%s child: %v\n%s", phase, err, out)
		}
		t.Logf("separate Windows process completed %s", phase)
	}
}

func checkRestartHistory(t *testing.T, base, phase string) {
	t.Helper()
	legacy := []NewMessage{{User, "旧格式历史"}, {AssistantReply, strings.Repeat("旧", 5461) + "!"}}
	long := []NewMessage{{User, "请保存中文历史"}, {AssistantReply, strings.Repeat("中", 6000)}}
	max := []NewMessage{{User, "请保存上限回复"}, {AssistantReply, strings.Repeat("文", 8192)}}
	short := []NewMessage{{User, "继续"}, {AssistantReply, "已恢复。"}}
	if len(legacy[1].Content) != 16384 || len(long[1].Content) != 18000 || len(max[1].Content) != 24576 {
		t.Fatal("invalid UTF-8 boundary fixture")
	}
	store := mustOpen(t, base, accountA)
	receiptPath := filepath.Join(base, "synthetic-restart-receipt.json")
	type restartReceipts struct{ Legacy, Max, Final WriteResult }
	var receipts restartReceipts
	save := func() {
		raw, err := json.Marshal(receipts)
		checkErr(t, err, nil)
		checkErr(t, os.WriteFile(receiptPath, raw, 0600), nil)
	}
	if phase == "restart-legacy" {
		created := create(t, store, GPT, "restart-create", syntheticTitle)
		var err error
		receipts.Legacy, err = store.Append(ctx, GPT, created.ID, Mutation{"restart-old-limit", 1}, legacy)
		checkErr(t, err, nil)
		save()
		return
	}
	raw, err := os.ReadFile(receiptPath)
	checkErr(t, err, nil)
	checkErr(t, json.Unmarshal(raw, &receipts), nil)
	id := receipts.Legacy.ID
	maxMutation := Mutation{"restart-max-limit", 3}
	if phase == "restart-write" {
		old, err := store.Get(ctx, GPT, id, Page{})
		checkErr(t, err, nil)
		if old.Conversation != receipts.Legacy.Conversation || len(old.Messages) != 2 || old.Messages[1].Content != legacy[1].Content {
			t.Fatal("could not read the old-size format 1 commit in a fresh process")
		}
		_, err = store.Append(ctx, GPT, id, Mutation{"restart-over-old-limit", 2}, long)
		checkErr(t, err, nil)
		receipts.Max, err = store.Append(ctx, GPT, id, maxMutation, max)
		checkErr(t, err, nil)
		_, err = store.Append(ctx, GPT, id, Mutation{"restart-rejected", 4},
			[]NewMessage{{User, "这条不得被部分保存"}, {AssistantReply, max[1].Content + "!"}})
		checkErr(t, err, ErrInvalid)
		receipts.Final, err = store.Append(ctx, GPT, id, Mutation{"restart-short-follow-up", 4}, short)
		checkErr(t, err, nil)
		save()
		_, sealed := current(t, store)
		for _, copy := range sealed {
			if bytes.Contains(copy, []byte(max[1].Content[:1024])) {
				t.Fatal("long response exposed in a stored replica")
			}
		}
		return
	}
	got, err := store.Get(ctx, GPT, id, Page{})
	checkErr(t, err, nil)
	want := append(append(append(legacy, long...), max...), short...)
	if got.Conversation != receipts.Final.Conversation || len(got.Messages) != len(want) {
		t.Fatal("restart changed conversation identity, version or message count")
	}
	for i, message := range got.Messages {
		if message.Role != want[i].Role || message.Content != want[i].Content || message.Sequence != i+1 {
			t.Fatalf("restart changed UTF-8 content, role or order at message %d", i+1)
		}
	}
	other := mustOpen(t, base, accountB)
	_, err = other.Get(ctx, GPT, id, Page{})
	checkErr(t, err, ErrNotFound)
	_, err = store.Get(ctx, Gemini, id, Page{})
	checkErr(t, err, ErrNotFound)
	replayed, err := store.Append(ctx, GPT, id, maxMutation, max)
	checkErr(t, err, nil)
	if replayed != receipts.Max {
		t.Fatal("restart did not preserve the original idempotent write receipt")
	}
}

func TestDetailPaginationPreservesEscapedMessagesAcrossReceiptCap(t *testing.T) {
	s := mustOpen(t, t.TempDir(), accountA)
	created := create(t, s, GPT, "max-page-create", syntheticTitle)
	for i := 0; i < MaxMessagePageSize; i += 2 {
		content := strings.Repeat("\x01", MaxMessageBytes-2) + strconv.Itoa(10+i)
		_, err := s.Append(ctx, GPT, created.ID, Mutation{"max-page-append-" + strconv.Itoa(i), uint64(1 + i/2)},
			[]NewMessage{{User, content}, {AssistantReply, content}})
		checkErr(t, err, nil)
	}
	page, err := s.Get(ctx, GPT, created.ID, Page{Limit: MaxMessagePageSize})
	checkErr(t, err, nil)
	if len(page.Messages) == 0 || len(page.Messages) >= MaxMessagePageSize || page.NextCursor == "" {
		t.Fatal("escape-heavy messages must paginate to fit the receipt limit")
	}
	next, err := s.Get(ctx, GPT, created.ID, Page{Limit: MaxMessagePageSize, Cursor: page.NextCursor})
	checkErr(t, err, nil)
	if next.NextCursor != "" || len(page.Messages)+len(next.Messages) != MaxMessagePageSize {
		t.Fatal("page boundary lost messages or returned an extra cursor")
	}
	for i, m := range append(page.Messages, next.Messages...) {
		if m.Sequence != i+1 || len(m.Content) != MaxMessageBytes || !strings.HasSuffix(m.Content, strconv.Itoa(10+i-i%2)) {
			t.Fatal("page boundary altered the order or content of a message")
		}
	}
}

func TestStorageChildProcess(t *testing.T) {
	mode := os.Getenv("AETHER_CHAT_TEST_CHILD")
	if mode == "" {
		return // This entry point is exercised by the parent test.
	}
	base := os.Getenv("AETHER_CHAT_TEST_BASE")
	if mode == "restart-legacy" || mode == "restart-write" || mode == "restart-read" {
		checkRestartHistory(t, base, mode)
		return
	}
	s := storeAt(base, accountA)
	if mode == "blocked" {
		deadline, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		_, err := s.List(deadline, GPT, Page{})
		checkErr(t, err, context.DeadlineExceeded)
		return
	}
	if mode == "interrupt" {
		checkErr(t, s.withLock(ctx, func(d privateDir) error {
			head, _, err := s.load(d)
			if err != nil {
				return err
			}
			sealed, err := d.read(replicas[head.Generation%2][0], maxSealedBytes)
			if err != nil {
				return err
			}
			for _, name := range replicas[(head.Generation+1)%2] {
				if err := d.replace(name, sealed); err != nil {
					return err
				}
			}
			f, err := d.file(stageName, syscall.GENERIC_WRITE, 0, syscall.CREATE_NEW, writeThrough)
			if err != nil {
				return err
			}
			if _, err := f.Write(sealed); err != nil || f.Sync() != nil {
				return ErrUnavailable
			}
			os.Exit(23) // Simulate a process stopping before any deferred cleanup.
			return nil
		}), nil)
		t.Fatal("interruption fixture did not exit")
	}
	_, err := s.Append(ctx, GPT, os.Getenv("AETHER_CHAT_TEST_CONVERSATION"), Mutation{mode, 1}, []NewMessage{{User, syntheticBody}})
	if errors.Is(err, ErrConflict) {
		os.Stdout.WriteString("version-conflict-writer\n")
		return
	}
	checkErr(t, err, nil)
	os.Stdout.WriteString("committed-writer\n")
}
