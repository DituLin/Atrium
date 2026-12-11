-- Keep idempotency tombstones: an uncertain physical effect is never retried.
CREATE TABLE iot_action_operations (
 id TEXT PRIMARY KEY,
 principal_id TEXT NOT NULL REFERENCES integration_principals(id),
 request_id TEXT NOT NULL,
 body TEXT NOT NULL CHECK(json_valid(body)),
 UNIQUE(principal_id, request_id)
);
