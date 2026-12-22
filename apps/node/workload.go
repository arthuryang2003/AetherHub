package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	kindSHA     = "cpu-sha256-v1"
	kindRender  = "cpu-render-v1"
	kindSummary = "cpu-summary-v1"
)

var kinds = []string{kindSummary, kindRender, kindSHA}
var hex32 = regexp.MustCompile(`^[0-9a-f]{64}$`)
var errWork = errors.New("unsupported or invalid fixed local task")

type taskClaim struct {
	ID        string    `json:"task_id"`
	Kind      string    `json:"kind"`
	Lease     string    `json:"lease_token"`
	Deadline  time.Time `json:"lease_expires_at"`
	Challenge *string   `json:"challenge,omitempty"`
	Seed      *int      `json:"seed,omitempty"`
	Text      *string   `json:"text,omitempty"`
}
type taskResult struct {
	Outcome string `json:"outcome"`
	SHA     string `json:"sha256,omitempty"`
	PNG     string `json:"png,omitempty"`
	Summary string `json:"summary,omitempty"`
}

func execute(ctx context.Context, t taskClaim) (taskResult, error) {
	if ctx.Err() != nil {
		return taskResult{}, errWork
	}
	switch t.Kind {
	case kindSummary:
		if t.Text == nil || t.Challenge != nil || t.Seed != nil {
			return taskResult{}, errWork
		}
		r, e := summarize(*t.Text)
		if e != nil {
			return taskResult{}, e
		}
		return taskResult{Outcome: "succeeded", Summary: r}, nil
	case kindRender:
		if t.Seed == nil || *t.Seed < 0 || *t.Seed > 255 || t.Text != nil || t.Challenge != nil {
			return taskResult{}, errWork
		}
		r, e := drawFrame(ctx, *t.Seed)
		if e != nil {
			return taskResult{}, e
		}
		return taskResult{Outcome: "succeeded", PNG: r}, nil
	case kindSHA:
		if t.Challenge == nil || !hex32.MatchString(*t.Challenge) || t.Text != nil || t.Seed != nil {
			return taskResult{}, errWork
		}
		b, e := hex.DecodeString(*t.Challenge)
		if e != nil {
			return taskResult{}, errWork
		}
		d := sha256.Sum256(b)
		return taskResult{Outcome: "succeeded", SHA: hex.EncodeToString(d[:])}, nil
	default:
		return taskResult{}, errWork
	}
}

func boundedSource(s string) bool {
	return len(s) > 0 && len(s) <= 4000 && strings.TrimSpace(s) == s && utf8.ValidString(s) &&
		strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) < 0
}

// summarize is deliberately extractive, not LLM output. Rank contiguous
// sentence candidates by rare/useful terms which recur elsewhere in the source,
// then return selected spans in source order. No synthesized text, I/O or model.
func summarize(s string) (string, error) {
	if !boundedSource(s) {
		return "", errWork
	}
	type candidate struct {
		text  string
		terms []string
		score int
		pos   int
	}
	var c []candidate
	start := 0
	add := func(end int) {
		txt := strings.TrimSpace(s[start:end])
		start = end
		if txt == "" {
			return
		}
		if len(txt) > 330 {
			// Preserve a bounded prefix ending at a rune boundary.
			n := 330
			for n > 0 && !utf8.RuneStart(txt[n]) {
				n--
			}
			txt = strings.TrimSpace(txt[:n])
		}
		if txt != "" {
			c = append(c, candidate{text: txt, terms: terms(txt), pos: len(c)})
		}
	}
	for i, r := range s {
		switch r {
		case '\n', '\r', '\t':
			add(i)
			start = i + utf8.RuneLen(r)
		case '。', '！', '？', '!', '?', '；', ';':
			add(i + utf8.RuneLen(r))
		case '.':
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\n' {
				add(i + 1)
			}
		}
	}
	add(len(s))
	if len(c) == 0 {
		return "", errWork
	}
	count := map[string]int{}
	for _, x := range c {
		for _, w := range x.terms {
			count[w]++
		}
	}
	for i := range c {
		for _, w := range c[i].terms {
			if count[w] > 1 {
				c[i].score += min(count[w], 4)
			}
		}
		c[i].score = c[i].score*4 + min(len(c[i].terms), 15)
	}
	sort.SliceStable(c, func(i, j int) bool { return c[i].score > c[j].score })
	chosen := []candidate{}
	used := map[string]bool{}
	for _, x := range c {
		if !used[x.text] {
			chosen = append(chosen, x)
			used[x.text] = true
		}
		if len(chosen) == 3 {
			break
		}
	}
	sort.Slice(chosen, func(i, j int) bool { return chosen[i].pos < chosen[j].pos })
	lines := []string{}
	for _, x := range chosen {
		lines = append(lines, x.text)
	}
	return strings.Join(lines, "\n"), nil
}

func terms(s string) []string {
	seen := map[string]struct{}{}
	var out []string
	put := func(v string) {
		if _, ok := seen[v]; v != "" && !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	var word strings.Builder
	flush := func() {
		if word.Len() >= 3 {
			put(word.String())
		}
		word.Reset()
	}
	var prev rune
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			flush()
			if prev != 0 {
				put(string([]rune{prev, r}))
			}
			prev = r
			continue
		}
		prev = 0
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word.WriteRune(unicode.ToLower(r))
		} else {
			flush()
		}
	}
	flush()
	return out
}

// drawFrame synthesizes an original fictional landscape. Only its fixed seed
// affects palette and shapes. It never opens media, files, devices or libraries.
func drawFrame(ctx context.Context, seed int) (string, error) {
	const w, h = 160, 90
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		if ctx.Err() != nil {
			return "", errWork
		}
		for x := 0; x < w; x++ {
			c := color.RGBA{uint8(23 + y/3), uint8(42 + y/2), uint8(69 + y/2), 255}
			sunx := 104 + seed%22
			if (x-sunx)*(x-sunx)+(y-28)*(y-28) < 119 {
				c = color.RGBA{244, uint8(164 + seed%65), 99, 255}
			}
			ridge := 62 - ((x+seed%15)%61)/2
			if y > ridge && x < 113 {
				c = color.RGBA{51, uint8(91 + seed%29), 96, 255}
			}
			if y > 64-((157-x+seed%22)%68)/3 && x > 51 {
				c = color.RGBA{48, 80, uint8(111 + seed%36), 255}
			}
			if y > 67 {
				c = color.RGBA{uint8(15 + (x+y+seed)%9), uint8(48 + (y - 67)), uint8(83 + (y-67)/2), 255}
			}
			if y > 68 && ((x*5+y*37+seed)%97) < 3 {
				c = color.RGBA{107, 143, 155, 255}
			}
			im.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if e := png.Encode(&b, im); e != nil || b.Len() > 48<<10 || ctx.Err() != nil {
		return "", errWork
	}
	return base64.StdEncoding.EncodeToString(b.Bytes()), nil
}
