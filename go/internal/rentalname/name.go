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

// Short default names encode the original MuMu name using the bound index.
// Custom names have a distinct separator, even if the name itself is "#3".
var prefixPattern = regexp.MustCompile(`^【(?:[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}(?:已)?到期|待清理|模板专用|空闲)(?: [^\s【】]+)?】`)

func defaultName(index string) string {
	if index == "0" {
		return "MuMu安卓设备"
	}
	return "MuMu安卓设备-" + index
}

func Base(title, vmIndex string) string {
	if prefix := prefixPattern.FindString(title); prefix != "" {
		rest := title[len(prefix):]
		if rest == "#"+vmIndex {
			return defaultName(vmIndex)
		}
		if name, ok := strings.CutPrefix(rest, " · "); ok && name != "" {
			return name
		}
	}
	// Agents through 0.8.1 appended the managed label to the original name.
	index := strings.LastIndex(title, marker)
	if index > 0 && suffixPattern.MatchString(title[index:]) {
		return title[:index]
	}
	return title
}

func Title(current, vmIndex, prefix string) string {
	base := Base(current, vmIndex)
	if prefix == "" {
		return base
	}
	if base == defaultName(vmIndex) {
		return prefix + "#" + vmIndex
	}
	return prefix + " · " + base
}

func (label Label) Prefix() (string, bool) {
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
		name = " " + name
	}
	switch label.State {
	case "available":
		return "【空闲】", true
	case "template":
		return "【模板专用】", true
	case "cleaning":
		return "【待清理" + name + "】", true
	case "leased", "expired":
		if label.EndsAt == nil || label.EndsAt.IsZero() {
			return "", false
		}
		status := "到期"
		if label.State == "expired" {
			status = "已到期"
		}
		return "【" + label.EndsAt.In(beijing).Format("01-02 15:04") + status + name + "】", true
	default:
		return "", false
	}
}
