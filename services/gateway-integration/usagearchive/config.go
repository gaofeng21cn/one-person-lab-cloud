package usagearchive

import (
	"fmt"
	"strings"
)

// NewStoreFromEnv configures the optional archive. No archive setting means the
// feature is disabled; a partial GCS setting is a startup configuration error.
func NewStoreFromEnv(getenv func(string) string) (Store, error) {
	if getenv == nil {
		return nil, nil
	}
	dir := strings.TrimSpace(getenv("OPL_GATEWAY_USAGE_ARCHIVE_DIR"))
	bucket := strings.TrimSpace(getenv("OPL_GATEWAY_USAGE_ARCHIVE_GCS_BUCKET"))
	if dir != "" {
		return NewFSStore(dir, getenv("OPL_GATEWAY_USAGE_ARCHIVE_GCS_PREFIX"))
	}
	if bucket == "" {
		return nil, nil
	}
	saJSON := strings.TrimSpace(getenv("OPL_GATEWAY_USAGE_ARCHIVE_GCS_SA_JSON"))
	saFile := strings.TrimSpace(getenv("OPL_GATEWAY_USAGE_ARCHIVE_GCS_SA_FILE"))
	if (saJSON == "") == (saFile == "") {
		return nil, fmt.Errorf("exactly one of OPL_GATEWAY_USAGE_ARCHIVE_GCS_SA_JSON or OPL_GATEWAY_USAGE_ARCHIVE_GCS_SA_FILE is required")
	}
	prefix := strings.TrimSpace(getenv("OPL_GATEWAY_USAGE_ARCHIVE_GCS_PREFIX"))
	if prefix == "" {
		prefix = "v1"
	}
	return NewGCSStore(GCSConfig{Bucket: bucket, Prefix: prefix, CredentialsJSON: saJSON, CredentialsFile: saFile})
}
