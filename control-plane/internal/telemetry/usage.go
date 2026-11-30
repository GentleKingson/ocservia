package telemetry

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	userstore "github.com/GentleKingson/ocservia/control-plane/internal/useroperations/store"
	"github.com/google/uuid"
)

var ErrInvalidUsageSample = errors.New("usage sample is invalid")

// RecordUsageTx accounts for the next snapshot. The caller must hold the node
// lock before loading cursors and must not replace the previous snapshot yet.
func RecordUsageTx(ctx context.Context, tx *postgres.Tx, nodeID uuid.UUID, snap Snapshot, samples []Session) error {
	if len(samples) == 0 {
		return nil
	}
	if snap.ObservedAt.IsZero() {
		return ErrInvalidUsageSample
	}
	keys := make([]userstore.UsageKey, 0, len(samples))
	seenKeys := make(map[userstore.UsageKey]struct{}, len(samples))
	for _, sample := range samples {
		if sample.BytesIn < 0 || sample.BytesOut < 0 || sample.ConnectedAt.IsZero() {
			return ErrInvalidUsageSample
		}
		key := userstore.UsageKey{SessionID: sample.ID, Connected: sample.ConnectedAt.UTC().Truncate(time.Microsecond)}
		if _, seen := seenKeys[key]; !seen {
			seenKeys[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, compareUsageKey)
	store := tx.UsageStore()
	cursors, err := store.LockCursors(ctx, nodeID, keys)
	if err != nil {
		return err
	}
	type deltaKey struct {
		username    string
		period      string
		periodStart time.Time
	}
	deltas := make(map[deltaKey]*userstore.UsageDelta, len(keys)*2)
	dirtyCursors := make(map[userstore.UsageKey]userstore.UsageCursor, len(keys))
	observed := snap.ObservedAt.UTC().Truncate(time.Microsecond)
	periods := [...]struct {
		kind  string
		start time.Time
	}{{"monthly", monthStart(observed)}, {"lifetime", time.Unix(0, 0).UTC()}}

	for _, sample := range samples {
		connected := sample.ConnectedAt.UTC().Truncate(time.Microsecond)
		key := userstore.UsageKey{SessionID: sample.ID, Connected: connected}
		current := userstore.UsageCursor{
			SessionID: sample.ID, Username: sample.Username, Connected: sample.ConnectedAt, ObservedAt: observed,
			RXBytes: sample.BytesIn, TXBytes: sample.BytesOut, Estimated: sample.StartEstimated,
			Generation: sample.Generation, VPNIP: sample.VPNIP, BootID: snap.BootID, Instance: snap.AgentInstance,
		}
		prior, hasPrior := cursors[key]
		if hasPrior && !observed.After(prior.ObservedAt) {
			continue
		}
		if hasPrior && !continuesUsage(prior, current) {
			prior, hasPrior = userstore.UsageCursor{}, false
		}
		current.Connected = connected
		if hasPrior && current.Generation == "" {
			current.Generation = prior.Generation
		}
		if !hasPrior && sample.StartEstimated {
			// -1 represents a direction with no trustworthy baseline (SQL NULL).
			prior.RXBytes, prior.TXBytes = -1, -1
		}
		if sample.BytesInMissing {
			current.RXBytes = prior.RXBytes
		}
		if sample.BytesOutMissing {
			current.TXBytes = prior.TXBytes
		}
		deltaRX, deltaTX := usageIncrement(prior.RXBytes, current.RXBytes), usageIncrement(prior.TXBytes, current.TXBytes)
		cursors[key] = current
		dirtyCursors[key] = current
		if sample.BytesInMissing && sample.BytesOutMissing {
			continue // Preserve cursor continuity without claiming a usage observation.
		}
		for _, period := range periods {
			dk := deltaKey{username: sample.Username, period: period.kind, periodStart: period.start}
			agg, exists := deltas[dk]
			if !exists {
				agg = &userstore.UsageDelta{Username: sample.Username, Period: period.kind, PeriodStart: period.start}
				deltas[dk] = agg
			}
			agg.RXBytes = saturatingAddInt64(agg.RXBytes, deltaRX)
			agg.TXBytes = saturatingAddInt64(agg.TXBytes, deltaTX)
			if !sample.BytesInMissing {
				agg.RXObservedAt = &observed
			}
			if !sample.BytesOutMissing {
				agg.TXObservedAt = &observed
			}
		}
	}
	if len(dirtyCursors) == 0 {
		return nil
	}
	cursorRows := make([]userstore.UsageCursor, 0, len(dirtyCursors))
	for _, cursor := range dirtyCursors {
		cursorRows = append(cursorRows, cursor)
	}
	slices.SortFunc(cursorRows, func(a, b userstore.UsageCursor) int {
		return compareUsageKey(userstore.UsageKey{SessionID: a.SessionID, Connected: a.Connected}, userstore.UsageKey{SessionID: b.SessionID, Connected: b.Connected})
	})
	if err := store.PutCursors(ctx, nodeID, cursorRows); err != nil {
		return err
	}
	usageRows := make([]userstore.UsageDelta, 0, len(deltas))
	for _, delta := range deltas {
		usageRows = append(usageRows, *delta)
	}
	slices.SortFunc(usageRows, compareUsageDelta)
	return store.AddUsageBatch(ctx, nodeID, usageRows)
}

func continuesUsage(p, s userstore.UsageCursor) bool {
	if p.Username != s.Username || p.BootID != "" && p.BootID != s.BootID ||
		p.VPNIP != "" && s.VPNIP != "" && p.VPNIP != s.VPNIP ||
		p.Generation != "" && s.Generation != "" && p.Generation != s.Generation {
		return false
	}
	if p.Connected.Equal(s.Connected.Truncate(time.Microsecond)) {
		return true
	}
	if s.Estimated {
		return p.Instance != s.Instance
	}
	// Refining a first-seen or minute-only start cannot move it past the previous observation.
	return !s.Connected.After(p.ObservedAt) && (p.Estimated || p.Connected.Equal(s.Connected.Truncate(time.Minute)))
}

func usageIncrement(prior, current int64) int64 {
	if prior < 0 {
		return 0 // First measured value after an unknown start is the baseline.
	}
	if current < prior {
		return current // A measured counter reset starts a new epoch.
	}
	return current - prior
}

func compareUsageKey(a, b userstore.UsageKey) int {
	if c := cmp.Compare(a.SessionID, b.SessionID); c != 0 {
		return c
	}
	return a.Connected.Compare(b.Connected)
}

func compareUsageDelta(a, b userstore.UsageDelta) int {
	if c := cmp.Compare(a.Username, b.Username); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Period, b.Period); c != 0 {
		return c
	}
	return a.PeriodStart.Compare(b.PeriodStart)
}

func saturatingAddInt64(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}

func monthStart(v time.Time) time.Time {
	v = v.UTC()
	return time.Date(v.Year(), v.Month(), 1, 0, 0, 0, 0, time.UTC)
}
