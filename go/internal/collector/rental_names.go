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
	updateRentalName(context.Context, string, string) (bool, error)
}

type rentalNameChange struct {
	localID string
	index   string
	prefix  string
}

type rentalNameBatch struct {
	report  bool
	changes []rentalNameChange
	expires time.Time
}

func (r *Runner) queueRentalNames(found []Device, labels []rentalname.Label, report bool, expires time.Time) {
	latest := make(map[string]Device, len(found))
	for _, device := range found {
		latest[device.ID] = device
	}
	batch := rentalNameBatch{expires: expires, report: report}
	for _, label := range labels {
		device := latest[label.LocalID]
		current := device.localTitle
		prefix, valid := label.Prefix()
		if valid && current != "" && rentalname.Title(current, device.Index, prefix) != current {
			batch.changes = append(batch.changes, rentalNameChange{localID: label.LocalID, index: device.Index, prefix: prefix})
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
		prefix string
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
				if last.prefix == change.prefix && last.retry.After(time.Now()) {
					continue
				}
				changed, err := r.mumuNames.updateRentalName(work, change.localID, change.prefix)
				if err != nil {
					if work.Err() == nil {
						retries[change.localID] = attempt{change.prefix, time.Now().Add(30 * time.Second)}
						if batch.report {
							r.ops.log("rental_name_failed", change.index)
						}
						slog.Warn("同步 MuMu 租约名称失败", "instance", change.localID, "error", err)
					}
					continue
				}
				if changed && batch.report {
					r.ops.log("rental_name_verified", change.index)
				}
				delete(retries, change.localID)
			}
			cancel()
		}
	}
}

// A queued snapshot may already be stale by the time the manager is queried.
func (m *MuMu) updateRentalName(ctx context.Context, localID, prefix string) (bool, error) {
	binding, ok := m.lookupBinding(localID)
	if !ok {
		return false, fmt.Errorf("实例尚未在本机绑定")
	}
	before, err := m.boundInstance(ctx, binding)
	if err != nil {
		return false, err
	}
	desired := rentalname.Title(before.Name, binding.Index, prefix)
	if before.Name == desired {
		return false, nil
	}
	raw, commandErr := m.managerCommand(ctx, 4*time.Second, "rename", "-v", binding.Index, "-n", desired)
	after, verifyErr := m.boundInstance(ctx, binding)
	if verifyErr == nil && after.Name == desired {
		return true, nil
	}
	if commandErr != nil {
		return false, commandErr
	}
	if err := controlError(raw, binding.Index); err != nil {
		return false, err
	}
	if verifyErr != nil {
		return false, verifyErr
	}
	if after.Name != before.Name && strings.HasPrefix(desired, after.Name) {
		_, _ = m.managerCommand(ctx, 2*time.Second, "rename", "-v", binding.Index, "-n", before.Name)
	}
	return false, fmt.Errorf("MuMuManager 未确认实例新名称")
}
