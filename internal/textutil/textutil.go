package textutil

import (
	"fmt"
	"math"
	"time"
	"unicode"
)

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

func Tokens(s string) []string {
	var out []string
	var word, han []rune
	flushWord := func() {
		if len(word) >= 2 {
			out = append(out, string(word))
		}
		word = word[:0]
	}
	flushHan := func() {
		if len(han) == 1 {
			out = append(out, string(han))
		}
		for i := 0; i+1 < len(han); i++ {
			out = append(out, string(han[i:i+2]))
		}
		han = han[:0]
	}
	for _, r := range s {
		switch {
		case isCJK(r):
			flushWord()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word = append(word, unicode.ToLower(r))
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return out
}

func TokenSet(s string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, t := range Tokens(s) {
		set[t] = struct{}{}
	}
	return set
}

func EstimateTokens(s string) int {
	var f float64
	for _, r := range s {
		if r >= 0x2E80 {
			f += 0.7
		} else {
			f += 0.25
		}
	}
	return int(math.Ceil(f))
}

func Truncate(s string, n int) string {
	if n <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func HeadTail(s string, n int) string {
	r := []rune(s)
	if n <= 0 || len(r) <= n {
		return s
	}
	head := n * 2 / 3
	tail := n - head
	return string(r[:head]) + "\n…\n" + string(r[len(r)-tail:])
}

func unit(a int, ua string, b int, ub string) string {
	if b > 0 {
		return fmt.Sprintf("%d%s%d%s", a, ua, b, ub)
	}
	return fmt.Sprintf("%d%s", a, ua)
}

func HumanDuration(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	if d < time.Minute {
		return "不到1分钟"
	}
	days := int(d / (24 * time.Hour))
	h := int(d % (24 * time.Hour) / time.Hour)
	m := int(d % time.Hour / time.Minute)
	switch {
	case days >= 365:
		return unit(days/365, "年", days%365/30, "个月")
	case days >= 30:
		return unit(days/30, "个月", days%30, "天")
	case days > 0:
		return unit(days, "天", h, "小时")
	case h > 0:
		return unit(h, "小时", m, "分钟")
	default:
		return fmt.Sprintf("%d分钟", m)
	}
}
