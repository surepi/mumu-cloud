package rentalname

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

const marker = " 【租约 "

var suffixPattern = regexp.MustCompile(`^ 【租约 ([^\s【】]+ )?([0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2} (到期|已到期)|待清理|模板专用)】$`)
var beijing = time.FixedZone("Asia/Shanghai", 8*3600)

type Label struct {
	LocalID string     `json:"local_id"`
	State   string     `json:"state"`
	Tenant  string     `json:"tenant,omitempty"`
	EndsAt  *time.Time `json:"ends_at,omitempty"`
}

func Base(title string) string {
	index := strings.LastIndex(title, marker)
	if index > 0 && suffixPattern.MatchString(title[index:]) {
		return title[:index]
	}
	return title
}

func (label Label) Suffix() (string, bool) {
	if label.State == "clear" {
		return "", true
	}
	name := strings.Map(func(ch rune) rune {
		switch {
		case unicode.IsControl(ch), ch == '【', ch == '】':
			return -1
		case unicode.IsSpace(ch):
			return '_'
		default:
			return ch
		}
	}, strings.TrimSpace(label.Tenant))
	if alias := []rune(name); len(alias) > 16 {
		name = string(alias[:15]) + "…"
	}
	if name != "" {
		name += " "
	}
	switch label.State {
	case "template":
		return marker + "模板专用】", true
	case "cleaning":
		return marker + name + "待清理】", true
	case "leased", "expired":
		if label.EndsAt == nil || label.EndsAt.IsZero() {
			return "", false
		}
		status := "到期"
		if label.State == "expired" {
			status = "已到期"
		}
		return marker + name + label.EndsAt.In(beijing).Format("01-02 15:04") + " " + status + "】", true
	default:
		return "", false
	}
}
