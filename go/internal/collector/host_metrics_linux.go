package collector

import (
	"context"
	"fmt"

	"mumu-cloud/internal/hostops"
)

func (m *MuMu) readHostMetrics() *hostops.Metrics { return nil }

func systemPower(context.Context, string) error {
	return fmt.Errorf("整机电源操作仅支持 Windows")
}
