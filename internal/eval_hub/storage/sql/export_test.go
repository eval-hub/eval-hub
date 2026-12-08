package sql

import (
	"database/sql"

	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
)

// WithTestPool directs a copy of the scoped store through a test driver.
func WithTestPool(store abstractions.Storage, pool *sql.DB) abstractions.Storage {
	scoped := *store.(*sqlStorage)
	scoped.pool = pool
	return &scoped
}

var ApplyPatches = applyPatches
var GetPassCriteriaThreshold = getPassCriteriaThreshold
var GetIsolationLevel = getIsolationLevel
var SetEvaluationJobUpdateAfterLockedReadHook = setEvaluationJobUpdateAfterLockedReadHook
var SetCollectionPatchBeforeLockedReadHook = setCollectionPatchBeforeLockedReadHook
var SetCollectionPatchAfterLockedReadHook = setCollectionPatchAfterLockedReadHook
