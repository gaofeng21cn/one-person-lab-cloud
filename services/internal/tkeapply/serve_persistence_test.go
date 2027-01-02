package tkeapply

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	contracts "opl-cloud/packages/contracts/go"
	"opl-cloud/services/internal/stackprofile"
)

func TestEnsureServePersistenceMountAndBuildApplyBundle(t *testing.T) {
	t.Run("legacy revision without ServiceStackProfile is unchanged", func(t *testing.T) {
		input := testInput(t)
		placement := testPlacement()
		if HasServiceStackProfile(input) {
			t.Fatal("legacy input unexpectedly detected as ServiceStackProfile")
		}
		bundle := BuildApplyBundle(input, placement, testInstallation(), nil)
		container := bundle.Components[0].Deployment.Spec.Template.Spec.Containers[0]
		if container.SecurityContext != nil {
			t.Fatalf("legacy container gained unexpected security context: %#v", container.SecurityContext)
		}
		for _, env := range container.Env {
			if env.Name != nil && *env.Name == ServeBackupBeforeUpgradeEnv {
				t.Fatalf("legacy container gained unexpected %s env", ServeBackupBeforeUpgradeEnv)
			}
		}
	})

	t.Run("ServiceStackProfile revision mounts stable PVC with read-only rootfs and backup env", func(t *testing.T) {
		input := testInput(t)
		input.Revision.PersistentMounts = nil
		input.Revision.ConfigInputs = []contracts.WorkspaceApplicationConfigInput{
			{Name: "stack-profile", Target: stackprofile.ServeStackProfileMountPath},
		}
		placement := testPlacement()
		placement.StoragePVCName = "opl-ws-stable-data"

		bundle1 := BuildApplyBundle(input, placement, testInstallation(), nil)
		dep1 := bundle1.Components[0].Deployment
		c1 := dep1.Spec.Template.Spec.Containers[0]
		if c1.SecurityContext == nil || c1.SecurityContext.ReadOnlyRootFilesystem == nil || !*c1.SecurityContext.ReadOnlyRootFilesystem {
			t.Fatalf("expected readOnlyRootFilesystem=true, got %#v", c1.SecurityContext)
		}
		if c1.SecurityContext.AllowPrivilegeEscalation == nil || *c1.SecurityContext.AllowPrivilegeEscalation {
			t.Fatalf("expected allowPrivilegeEscalation=false, got %#v", c1.SecurityContext)
		}
		foundMount := false
		for _, m := range c1.VolumeMounts {
			if m.MountPath != nil && *m.MountPath == ServePersistenceRoot {
				foundMount = true
				if m.ReadOnly != nil && *m.ReadOnly {
					t.Fatalf("%s mount must be writable", ServePersistenceRoot)
				}
			}
		}
		if !foundMount {
			t.Fatalf("missing %s mount", ServePersistenceRoot)
		}
		foundBackupEnv := false
		for _, env := range c1.Env {
			if env.Name != nil && *env.Name == ServeBackupBeforeUpgradeEnv && env.Value != nil && *env.Value == "1" {
				foundBackupEnv = true
			}
		}
		if !foundBackupEnv {
			t.Fatalf("missing %s=1 env var", ServeBackupBeforeUpgradeEnv)
		}
		pvcClaim1 := ""
		for _, v := range dep1.Spec.Template.Spec.Volumes {
			if v.Name != nil && *v.Name == "workspace-data" && v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName != nil {
				pvcClaim1 = *v.PersistentVolumeClaim.ClaimName
			}
		}
		if pvcClaim1 != "opl-ws-stable-data" {
			t.Fatalf("unexpected PVC claim name %q", pvcClaim1)
		}

		// Upgrade image digest and runtime operation ID; PVC claim must remain identical.
		input.Revision.Image = "registry.test/app@sha256:2222222222222222222222222222222222222222222222222222222222222222"
		input.RuntimeOperationID = "runtime-operation-2"
		bundle2 := BuildApplyBundle(input, placement, testInstallation(), nil)
		pvcClaim2 := ""
		for _, v := range bundle2.Components[0].Deployment.Spec.Template.Spec.Volumes {
			if v.Name != nil && *v.Name == "workspace-data" && v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName != nil {
				pvcClaim2 = *v.PersistentVolumeClaim.ClaimName
			}
		}
		if pvcClaim2 != pvcClaim1 {
			t.Fatalf("PVC claim drifted across upgrade: %q -> %q", pvcClaim1, pvcClaim2)
		}
		_ = corev1.Volume{}
	})

	t.Run("unstable PVC names tied to digest, tag, or attempt fail closed", func(t *testing.T) {
		input := testInput(t)
		input.Revision.ConfigInputs = []contracts.WorkspaceApplicationConfigInput{
			{Name: "stack-profile", Target: stackprofile.ServeStackProfileMountPath},
		}
		for _, badPVC := range []string{
			"",
			"ws-data-sha256-abcdef",
			"ws-data:v2",
			"ws-data-111111111111",
			"ws-data-runtime-operation-1",
			"ws-data-attempt-2",
		} {
			if _, err := EnsureServePersistenceMount(input, badPVC); err == nil {
				t.Fatalf("expected error for unstable PVC %q", badPVC)
			}
		}
	})
}
