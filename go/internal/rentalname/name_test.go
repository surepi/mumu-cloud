package rentalname

import (
	"testing"
	"time"
)

func TestRentalTitleLifecycle(t *testing.T) {
	end := time.Date(2027, 1, 13, 16, 5, 0, 0, time.UTC)
	for _, tc := range []struct{ index, base, tail string }{
		{"0", "MuMu安卓设备", "#0"},
		{"3", "MuMu安卓设备-3", "#3"},
		{"3", "工作机", " · 工作机"},
		{"3", "#3", " · #3"},
		{"3", "工作机 【租约 自定义说明】", " · 工作机 【租约 自定义说明】"},
	} {
		current := tc.base + " 【租约 view3 01-13 10:00 到期】"
		for _, step := range []struct{ state, want string }{
			{"leased", "【01-14 00:05到期 view3】"},
			{"expired", "【01-14 00:05已到期 view3】"},
			{"cleaning", "【待清理 view3】"},
			{"available", "【空闲】"},
			{"leased", "【01-14 00:05到期 view3】"},
			{"template", "【模板专用】"},
			{"clear", ""},
		} {
			prefix, ok := (Label{State: step.state, Tenant: "view3", EndsAt: &end}).Prefix()
			if !ok || prefix != step.want {
				t.Fatalf("%s: %q", step.state, prefix)
			}
			want := prefix + tc.tail
			if prefix == "" {
				want = tc.base
			}
			current = Title(current, tc.index, prefix)
			if current != want || Base(current, tc.index) != tc.base || Title(current, tc.index, prefix) != current {
				t.Fatalf("%s: got %q, want %q", step.state, current, want)
			}
		}
	}
	if _, ok := (Label{State: "leased"}).Prefix(); ok {
		t.Fatal("missing expiry accepted")
	}
}
