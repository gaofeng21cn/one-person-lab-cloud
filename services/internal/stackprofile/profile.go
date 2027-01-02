package stackprofile

import shared "opl-cloud/packages/contracts/go/stackprofile"

const (
	// ServiceStackProfileSchemaV1 is the canonical schema identifier shared with OMA.
	ServiceStackProfileSchemaV1 = shared.ServiceStackProfileSchemaV1
	// ServeManifestSchemaV1 is the upstream OMA manifest schema identifier.
	ServeManifestSchemaV1 = shared.ServeManifestSchemaV1
	// ServePersistenceRoot is the sole persistent volume mount point inside the container.
	ServePersistenceRoot = shared.ServePersistenceRoot
	// ServeStackProfileMountPath is where the immutable profile JSON is placed inside the OCI image.
	ServeStackProfileMountPath = shared.ServeStackProfileMountPath
)

type (
	ServiceStackProfile    = shared.ServiceStackProfile
	StackCodeExecConfig    = shared.StackCodeExecConfig
	StackAuthConfig        = shared.StackAuthConfig
	StackAuthQuotas        = shared.StackAuthQuotas
	StackOIDCConfig        = shared.StackOIDCConfig
	StackMedicalReviewGate = shared.StackMedicalReviewGate
	StackPersistenceConfig = shared.StackPersistenceConfig
	StackBrandingConfig    = shared.StackBrandingConfig
	StackSourceManifestRef = shared.StackSourceManifestRef
)

var (
	ParseServiceStackProfile         = shared.ParseServiceStackProfile
	ValidateServiceStackProfile      = shared.ValidateServiceStackProfile
	CanonicalServiceStackProfileJSON = shared.CanonicalServiceStackProfileJSON
	ServiceStackProfileDigest        = shared.ServiceStackProfileDigest
	ParseAndVerifyDigest             = shared.ParseAndVerifyDigest
	ValidateProfileFilePath          = shared.ValidateProfileFilePath
)
