package collector

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"mumu-cloud/internal/rentalname"
)

type rentalNameSource interface {
	updateRentalName(context.Context, string, string) error
}

type rentalNameChange struct {
	localID string
	suffix  string
}

type rentalNameBatch struct {
	changes []rentalNameChange
	expires time.Time
}

func (r *Runner) queueRentalNames(found []Device, labels []rentalname.Label, expires time.Time) {
	latest := make(map[string]string, len(found))
	for _, device := range found {
		latest[device.ID] = device.localTitle
	}
	batch := rentalNameBatch{expires: expires}
	for _, label := range labels {
		current := latest[label.LocalID]
		suffix, valid := label.Suffix()
		if valid && current != "" && rentalname.Base(current)+suffix != current {
			batch.changes = append(batch.changes, rentalNameChange{label.LocalID, suffix})
		}
	}
	// Submit the most recent snapshot, including an empty set of changes.
	select {
	case <-r.nameUpdates:
	default:
	}
	r.nameUpdates <- batch
}

func (r *Runner) runRentalNames(ctx context.Context) {
	type attempt struct {
		suffix string
		retry  time.Time
	}
	retries := make(map[string]attempt)
	for {
		select {
		case <-ctx.Done():
			return
		case batch := <-r.nameUpdates:
			work, cancel := context.WithDeadline(ctx, batch.expires)
			for _, change := range batch.changes {
				if work.Err() != nil {
					break
				}
				last := retries[change.localID]
				if last.suffix == change.suffix && last.retry.After(time.Now()) {
					continue
				}
				if err := r.mumuNames.updateRentalName(work, change.localID, change.suffix); err != nil {
					if work.Err() == nil {
						retries[change.localID] = attempt{change.suffix, time.Now().Add(30 * time.Second)}
						slog.Warn("同步 MuMu 租约名称失败", "instance", change.localID, "error", err)
					}
					continue
				}
				delete(retries, change.localID)
			}
			cancel()
		}
	}
}

func (m *MuMu) updateRentalName(ctx context.Context, localID, suffix string) error {
	binding, ok := m.lookupBinding(localID)
	if !ok {
		return fmt.Errorf("实例尚未在本机绑定")
	}
	before, err := m.boundInstance(ctx, binding)
	if err != nil {
		return err
	}
	desired := rentalname.Base(before.Name) + suffix
	if before.Name == desired {
		return nil
	}
	raw, commandErr := m.managerCommand(ctx, 4*time.Second, "rename", "-v", binding.Index, "-n", desired)
	after, verifyErr := m.boundInstance(ctx, binding)
	if verifyErr == nil && after.Name == desired {
		return nil
	}
	if commandErr != nil {
		return commandErr
	}
	if err := controlError(raw, binding.Index); err != nil {
		return err
	}
	if verifyErr != nil {
		return verifyErr
	}
	if after.Name != before.Name && strings.HasPrefix(desired, after.Name) {
		_, _ = m.managerCommand(ctx, 2*time.Second, "rename", "-v", binding.Index, "-n", before.Name)
	}
	return fmt.Errorf("MuMuManager 未确认实例新名称")
}
