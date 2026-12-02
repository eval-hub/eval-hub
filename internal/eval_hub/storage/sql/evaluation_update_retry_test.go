package sql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/common"
	storageSQL "github.com/eval-hub/eval-hub/internal/eval_hub/storage/sql"
	"github.com/eval-hub/eval-hub/pkg/api"
	"modernc.org/sqlite"
)

func testEvaluationUpdateOutcomeAfterRetry(t *testing.T) {
	databaseName := getDBName()
	store, err := getTestStorage(t, "sqlite", databaseName)
	if err != nil {
		t.Fatal(err)
	}
	tenant := api.Tenant(common.GUID())
	scoped := store.WithTenant(tenant).WithOwner("owner")
	job := postProcessingTestJob(common.GUID(), tenant, api.EvaluationJobConfig{
		Benchmarks: []api.EvaluationBenchmarkConfig{
			{Ref: api.Ref{ID: "a"}, ProviderID: "provider"},
			{Ref: api.Ref{ID: "b"}, ProviderID: "provider"},
		},
	})
	if err := scoped.CreateEvaluationJob(job); err != nil {
		t.Fatal(err)
	}
	completion := func(index int) *api.StatusEvent {
		bench := job.Benchmarks[index]
		return &api.StatusEvent{BenchmarkStatusEvent: &api.BenchmarkStatusEvent{
			ID: bench.ID, ProviderID: bench.ProviderID, BenchmarkIndex: index, Status: api.StateCompleted,
		}}
	}

	connector, err := sqlite.NewConnector(getDBInMemoryURL(databaseName))
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	pool := sql.OpenDB(commitConnector{connector, func(tx driver.Tx) error {
		attempts++
		if attempts > 1 {
			return tx.Commit()
		}
		// A has computed pending -> running. Abort its commit, then let B
		// finish on the original connection before A gets its retry.
		if err := tx.Rollback(); err != nil {
			return err
		}
		if err := scoped.UpdateEvaluationJob(job.Resource.ID, completion(1)); err != nil {
			return err
		}
		return errors.New("forced serialization failure (SQLSTATE 40001)")
	}})
	t.Cleanup(func() { _ = pool.Close() })
	retrying := storageSQL.WithTestPool(scoped, pool)
	outcome, err := retrying.UpdateEvaluationJobWithOutcome(job.Resource.ID, completion(0))
	assertUpdateOutcome(t, outcome, err, api.OverallStateRunning, api.OverallStateCompleted)
	if attempts != 2 {
		t.Fatalf("got %d commit attempts, want 2", attempts)
	}
	stored, err := scoped.GetEvaluationJob(job.Resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status.State != outcome.NewState {
		t.Fatalf("stored state = %q, returned state = %q", stored.Status.State, outcome.NewState)
	}
}

// Intercept Commit at the driver boundary so the storage callback and retry
// loop run normally against the same SQLite database on both attempts.
type commitConnector struct {
	driver.Connector
	commit func(driver.Tx) error
}

func (c commitConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return commitConn{conn, c.commit}, nil
}

type commitConn struct {
	driver.Conn
	commit func(driver.Tx) error
}

func (c commitConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return commitTx{tx, c.commit}, nil
}

type commitTx struct {
	driver.Tx
	commit func(driver.Tx) error
}

func (tx commitTx) Commit() error { return tx.commit(tx.Tx) }
