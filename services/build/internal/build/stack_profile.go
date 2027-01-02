package build

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/stackprofile"
)

const (
	// ServiceStackProfileSchemaV1 is the canonical schema identifier shared with OMA.
	ServiceStackProfileSchemaV1 = stackprofile.ServiceStackProfileSchemaV1
	// ServeManifestSchemaV1 is the upstream OMA manifest schema identifier.
	ServeManifestSchemaV1 = stackprofile.ServeManifestSchemaV1
	// ServePersistenceRoot is the sole persistent volume mount point inside the container.
	ServePersistenceRoot = stackprofile.ServePersistenceRoot
	// ServeStackProfileMountPath is where the immutable profile JSON is placed inside the OCI image.
	ServeStackProfileMountPath = stackprofile.ServeStackProfileMountPath
)

// Type aliases preserve existing callers inside package build while sharing the
// canonical parser/validator/digest implementation with Capability and TKE apply.
type (
	ServiceStackProfile    = stackprofile.ServiceStackProfile
	StackCodeExecConfig    = stackprofile.StackCodeExecConfig
	StackAuthConfig        = stackprofile.StackAuthConfig
	StackAuthQuotas        = stackprofile.StackAuthQuotas
	StackOIDCConfig        = stackprofile.StackOIDCConfig
	StackMedicalReviewGate = stackprofile.StackMedicalReviewGate
	StackPersistenceConfig = stackprofile.StackPersistenceConfig
	StackBrandingConfig    = stackprofile.StackBrandingConfig
	StackSourceManifestRef = stackprofile.StackSourceManifestRef
)

// ParseServiceStackProfile strictly parses and validates a ServiceStackProfile JSON payload.
func ParseServiceStackProfile(raw []byte) (*ServiceStackProfile, error) {
	return stackprofile.ParseServiceStackProfile(raw)
}

// ValidateServiceStackProfile enforces all cross-field safety invariants.
var ValidateServiceStackProfile = stackprofile.ValidateServiceStackProfile

// ServiceStackProfileDigest computes the canonical SHA-256 digest of a validated profile.
func ServiceStackProfileDigest(p *ServiceStackProfile) (string, error) {
	return stackprofile.ServiceStackProfileDigest(p)
}

// BuildInputDigestWithProfile binds an optional ServiceStackProfile into the immutable
// snapshot digest. When profile is nil, it preserves BuildInputDigestBytes byte-for-byte
// so legacy 3-input snapshots remain fully compatible.
func BuildInputDigestWithProfile(in *api.BuildInputSnapshot, profile *ServiceStackProfile) ([]byte, string, error) {
	base := BuildInputDigestBytes(in)
	if len(base) == 0 {
		return nil, "", errors.New("Build input snapshot is not encodable")
	}
	if profile == nil {
		return base, digest(base), nil
	}
	profDigest, err := ServiceStackProfileDigest(profile)
	if err != nil {
		return nil, "", err
	}
	h := sha256.New()
	h.Write(base)
	h.Write([]byte("\nservice_stack_profile_digest:"))
	h.Write([]byte(profDigest))
	sum := "sha256:" + hex.EncodeToString(h.Sum(nil))
	envelope := append(append([]byte{}, base...), []byte("\nservice_stack_profile_digest:"+profDigest)...)
	return envelope, sum, nil
}

// FixedDockerfileWithProfile renders the single parameterized BuildKit recipe without
// maintaining combinatorial per-template Dockerfiles. When profile is nil, it returns
// FixedDockerfile(in) byte-identically.
func FixedDockerfileWithProfile(in *api.BuildInputSnapshot, profile *ServiceStackProfile, profileFile string) ([]byte, error) {
	base := FixedDockerfile(in)
	if profile == nil {
		return base, nil
	}
	profDigest, err := ServiceStackProfileDigest(profile)
	if err != nil {
		return nil, err
	}
	cleanFile, err := stackprofile.ValidateProfileFilePath(profileFile)
	if err != nil {
		return nil, err
	}
	extra := fmt.Sprintf("COPY --from=stack_profile --chown=0:0 --chmod=0444 %s %s\nLABEL org.opl.serve.stack-profile-digest=%q org.opl.serve.webui-template=%q org.opl.serve.isolation-tier=%q\n", cleanFile, ServeStackProfileMountPath, profDigest, profile.WebuiTemplate, profile.IsolationTier)
	marker := "ENTRYPOINT "
	idx := strings.LastIndex(string(base), marker)
	if idx < 0 {
		return append(base, []byte(extra)...), nil
	}
	var out bytes.Buffer
	out.Write(base[:idx])
	out.WriteString(extra)
	out.Write(base[idx:])
	return out.Bytes(), nil
}
