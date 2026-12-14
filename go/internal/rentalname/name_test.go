package rentalname

import (
	"testing"
	"time"
)

func TestLabelUsesBeijingTimeAndPreservesBase(t *testing.T) {
	end := time.Date(2027, 1, 13, 16, 5, 0, 0, time.UTC)
	label := Label{LocalID: "win-0", State: "leased", Tenant: "view0", EndsAt: &end}
	base := "MuMu安卓设备"
	suffix, ok := label.Suffix()
	if !ok || suffix != " 【租约 view0 01-14 00:05 到期】" {
		t.Fatalf("invalid active suffix: %q", suffix)
	}
	if Base(base+suffix) != base || Base(base+" 【租约 自定义说明】") != base+" 【租约 自定义说明】" {
		t.Fatal("only the generated suffix should be removed")
	}
	label.State = "expired"
	if suffix, ok := label.Suffix(); !ok || suffix != " 【租约 view0 01-14 00:05 已到期】" {
		t.Fatalf("invalid expiry suffix: %q", suffix)
	}
	label.State = "clear"
	if suffix, ok := label.Suffix(); !ok || suffix != "" {
		t.Fatal("available instances should recover their base name")
	}
	if _, ok := (Label{State: "leased"}).Suffix(); ok {
		t.Fatal("an active lease label should require a date")
	}
}
