/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import (
	"io"
	"net/http"

	"github.com/metaplay/cli/internal/tenantapi"
	"github.com/metaplay/cli/pkg/metahttp"
)

// Provider identifiers reported by the database operations API.
const (
	DatabaseProviderAWSRDS = "aws-rds"
	DatabaseProviderNone   = "none"
)

// Snapshot types as reported by the database operations API.
const (
	DatabaseSnapshotTypeManual    = "manual"
	DatabaseSnapshotTypeAutomated = "automated"
	DatabaseSnapshotTypeBackup    = "backup"
)

// Operation types as reported by the database operations API.
const (
	DatabaseOperationTypeSnapshotCreate = "snapshot-create"
	DatabaseOperationTypeSnapshotDelete = "snapshot-delete"
	DatabaseOperationTypeRollback       = "rollback"
)

// Operation statuses as reported by the database operations API.
const (
	DatabaseOperationStatusPending    = "pending"
	DatabaseOperationStatusInProgress = "in-progress"
	DatabaseOperationStatusCompleted  = "completed"
	DatabaseOperationStatusFailed     = "failed"
)

// Keep the names exposed to commands independent of the generated package.
type DatabaseCapabilitiesResponse = tenantapi.DatabaseCapabilitiesResponse
type DatabaseShardCapabilities = tenantapi.DatabaseShardCapabilities
type DatabaseRollbackWindow = tenantapi.DatabaseRollbackWindow

// DatabaseInfoResponse is the response from the database info endpoint.
type DatabaseInfoResponse = tenantapi.DatabaseInfoResponse

// DatabaseShardInfo describes the runtime state of a single database shard.
type DatabaseShardInfo = tenantapi.DatabaseShardInfo

// DatabaseSnapshotsResponse is the response from the list snapshots endpoint.
type DatabaseSnapshotsResponse = tenantapi.DatabaseSnapshotsResponse

// DatabaseSnapshot represents a single database snapshot. Name and Description
// are only populated for manual snapshots created via this API.
type DatabaseSnapshot = tenantapi.DatabaseSnapshot

// DatabaseOperationsResponse is the response from the list operations endpoint.
// Only in-progress operations are returned.
type DatabaseOperationsResponse struct {
	Operations []DatabaseOperation `json:"operations"`
}

// DatabaseOperation represents an async database operation (snapshot create,
// snapshot delete, or rollback). The OperationID is prefixed with the operation
// type (e.g. "snapshot-create:", "rollback:") and should be treated as opaque.
type DatabaseOperation tenantapi.DatabaseOperation

// IsTerminal reports whether the operation is in a terminal (completed or failed) state.
func (op *DatabaseOperation) IsTerminal() bool {
	return op.Status == DatabaseOperationStatusCompleted || op.Status == DatabaseOperationStatusFailed
}

// CreateDatabaseSnapshotRequest is the request body for creating a manual snapshot.
type CreateDatabaseSnapshotRequest = tenantapi.CreateDatabaseSnapshotRequest

// RollbackDatabaseRequest is the request body for initiating a point-in-time rollback.
type RollbackDatabaseRequest = tenantapi.RollbackDatabaseRequest

// ListDatabaseSnapshotsOptions are the query options supported by the list
// snapshots endpoint. Zero values mean "unset".
type ListDatabaseSnapshotsOptions struct {
	Type  string // Filter by snapshot type. Empty means all types.
	Limit int    // Max snapshots returned per shard. 0 means unlimited.
}

// GetDatabaseCapabilities returns the per-shard capabilities for the environment's
// database operations API. An environment without dedicated database support returns
// an empty Shards slice (no error).
func (target *TargetEnvironment) GetDatabaseCapabilities() (*DatabaseCapabilitiesResponse, error) {
	request, err := tenantapi.NewGetDatabaseCapabilitiesRequest("/", target.HumanID)
	return sendDatabaseRequest[DatabaseCapabilitiesResponse](target.StackApiClient, request, err)
}

// GetDatabaseInfo returns per-shard cluster metadata for the environment.
// Returns an HTTP 400 for environments without database operations support.
func (target *TargetEnvironment) GetDatabaseInfo() (*DatabaseInfoResponse, error) {
	request, err := tenantapi.NewGetDatabaseInfoRequest("/", target.HumanID)
	return sendDatabaseRequest[DatabaseInfoResponse](target.StackApiClient, request, err)
}

// ListDatabaseSnapshots returns snapshots across all shards, newest first.
// Supports optional type filter ("manual", "automated", "backup") and per-shard
// limit. Returns an empty list for unsupported environments (no error).
func (target *TargetEnvironment) ListDatabaseSnapshots(opts ListDatabaseSnapshotsOptions) (*DatabaseSnapshotsResponse, error) {
	params := tenantapi.ListDatabaseSnapshotsParams{}
	if opts.Type != "" {
		params.Type = new(tenantapi.ListDatabaseSnapshotsParamsType(opts.Type))
	}
	if opts.Limit > 0 {
		params.Limit = &opts.Limit
	}
	request, err := tenantapi.NewListDatabaseSnapshotsRequest("/", target.HumanID, &params)
	return sendDatabaseRequest[DatabaseSnapshotsResponse](target.StackApiClient, request, err)
}

// GetDatabaseSnapshot returns details for a single snapshot by identifier. The
// backend searches all shards so the caller does not need to know which shard
// owns the snapshot. Returns HTTP 404 if not found.
func (target *TargetEnvironment) GetDatabaseSnapshot(snapshotID string) (*DatabaseSnapshot, error) {
	request, err := tenantapi.NewGetDatabaseSnapshotRequest("/", target.HumanID, snapshotID)
	return sendDatabaseRequest[DatabaseSnapshot](target.StackApiClient, request, err)
}

// CreateDatabaseSnapshot initiates an async manual snapshot creation on the
// specified shard. Returns the initial operation with status "in-progress";
// poll GetDatabaseOperation to track completion.
func (target *TargetEnvironment) CreateDatabaseSnapshot(req *CreateDatabaseSnapshotRequest) (*DatabaseOperation, error) {
	// Leave body encoding to the transport so it can replay JSON on rate limits.
	request, err := tenantapi.NewCreateDatabaseSnapshotRequest("/", target.HumanID, *req)
	return sendDatabaseRequest[DatabaseOperation](target.StackApiClient, request, err)
}

// DeleteDatabaseSnapshot initiates an async manual snapshot deletion. Only
// manual snapshots in "available" state can be deleted. Returns the initial
// operation; poll GetDatabaseOperation to track completion (the operation
// resolves to "completed" once the snapshot is no longer visible).
func (target *TargetEnvironment) DeleteDatabaseSnapshot(snapshotID string) (*DatabaseOperation, error) {
	request, err := tenantapi.NewDeleteDatabaseSnapshotRequest("/", target.HumanID, snapshotID)
	return sendDatabaseRequest[DatabaseOperation](target.StackApiClient, request, err)
}

// RollbackDatabase initiates an async point-in-time rollback (via Aurora
// Backtrack for AWS RDS). TargetTime must be within the shard's rollback
// window as reported by GetDatabaseCapabilities.
func (target *TargetEnvironment) RollbackDatabase(req *RollbackDatabaseRequest) (*DatabaseOperation, error) {
	request, err := tenantapi.NewRollbackDatabaseRequest("/", target.HumanID, *req)
	return sendDatabaseRequest[DatabaseOperation](target.StackApiClient, request, err)
}

// ListDatabaseOperations returns in-progress database operations across all shards.
// Completed operations are not listed — use GetDatabaseOperation to look up a
// specific operation by ID. Useful for discovering operations after CLI disconnect.
func (target *TargetEnvironment) ListDatabaseOperations() (*DatabaseOperationsResponse, error) {
	request, err := tenantapi.NewListDatabaseOperationsRequest("/", target.HumanID)
	return sendDatabaseRequest[DatabaseOperationsResponse](target.StackApiClient, request, err)
}

// GetDatabaseOperation polls the status of a single async operation by ID.
// Returns HTTP 404 if the operation does not exist.
func (target *TargetEnvironment) GetDatabaseOperation(operationID string) (*DatabaseOperation, error) {
	request, err := tenantapi.NewGetDatabaseOperationRequest("/", target.HumanID, operationID)
	return sendDatabaseRequest[DatabaseOperation](target.StackApiClient, request, err)
}

// Database routes already use v1 on stacks predating discovery. The generated
// request owns the wire format and the shared transport owns auth and retries.
func sendDatabaseRequest[T any](client *metahttp.Client, req *http.Request, buildErr error) (*T, error) {
	if buildErr != nil {
		return nil, buildErr
	}
	var body any
	if req.Body != nil {
		defer func() { _ = req.Body.Close() }()
		var err error
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
	}
	result, err := metahttp.Request[T](client, req.Method, req.URL.RequestURI(), body, req.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	return &result, nil
}
