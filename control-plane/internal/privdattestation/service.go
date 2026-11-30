package privdattestation

import (
	"context"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
)

const AttestationCapability = "privd_result_attestation_v1"

type KeyStateMetric struct {
	State string `json:"state"`
	Total int64  `json:"total"`
}

func KeyStateMetrics(ctx context.Context, backend postgres.Database) ([]KeyStateMetric, error) {
	metrics := []KeyStateMetric{{State: "pending"}, {State: "active"}, {State: "revoked"}}
	if backend == nil {
		return metrics, nil
	}
	err := postgres.Within(ctx, backend, database.ReadCommitted, func(tx *postgres.Tx) error {
		counts, err := tx.PrivdAttestationStore().KeyStateCounts(ctx)
		if err != nil {
			return err
		}
		for index := range metrics {
			metrics[index].Total = counts[metrics[index].State]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return metrics, nil
}
