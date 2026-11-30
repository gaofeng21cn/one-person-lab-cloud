package fabric

import (
	"context"
	"errors"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

type archiveCOSFixture struct {
	head               ArchiveFact
	headErr, verifyErr error
	verifyCalls        int
}

func (c *archiveCOSFixture) Head(context.Context, string) (ArchiveFact, error) {
	return c.head, c.headErr
}
func (c *archiveCOSFixture) Verify(context.Context, ArchiveFact) error {
	c.verifyCalls++
	return c.verifyErr
}
func (*archiveCOSFixture) SignGET(context.Context, string, time.Duration) (string, error) {
	return "", nil
}
func (*archiveCOSFixture) Delete(context.Context, string) error { return nil }

func TestServerlessArchiveRetainsVolumeUntilCOSAndJobVerify(t *testing.T) {
	for _, tt := range []struct {
		name               string
		headErr, verifyErr error
		job                batchv1.JobConditionType
		deletes            bool
	}{
		{name: "COS unknown", headErr: ErrServerlessUnavailable, job: batchv1.JobComplete},
		{name: "SHA mismatch", verifyErr: ErrArchiveIntegrity, job: batchv1.JobComplete},
		{name: "previous job missing"},
		{name: "job failed", job: batchv1.JobFailed},
		{name: "confirmed archive", job: batchv1.JobComplete, deletes: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			in := ServerlessVolumeIntent{Placement: ServerlessPlacement{Target: TencentServerlessTarget{ID: "target", Region: "ap-guangzhou", Namespace: "workspaces"},
				AccountID: "account"}, TenantID: "tenant", WorkspaceID: "workspace", StorageID: "volume", ActionID: "operation"}
			key, err := WorkspaceArchiveKey("", in.TenantID, in.WorkspaceID, in.ActionID, ".tar.zst")
			if err != nil {
				t.Fatal(err)
			}
			fact := ArchiveFact{Key: key, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SizeBytes: 12}
			pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "workspaces", Name: in.Name(), UID: "claim-uid", Annotations: in.annotations()},
				Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pv-bssd"}}
			client := fake.NewSimpleClientset(pvc)
			if tt.job != "" {
				annotation := in.annotations()
				annotation["oplcloud.cn/archive-input"] = serverlessDigest(key + "\x00\x00" + "0")
				job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "opl-archive-" + serverlessDigest(in.StorageID+"\x00"+in.ActionID), Namespace: "workspaces", Annotations: annotation},
					Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: tt.job, Status: corev1.ConditionTrue}}}}
				if _, err = client.BatchV1().Jobs("workspaces").Create(ctx, job, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			cos := &archiveCOSFixture{head: fact, headErr: tt.headErr, verifyErr: tt.verifyErr}
			provider := &TencentServerlessProvider{
				env: func(key string) string {
					if key == "RUN_TENCENT_CREATE_RELEASE_EXECUTION" {
						return "1"
					}
					return ""
				},
				cos:     func(TencentServerlessTarget) (ServerlessCOS, error) { return cos, nil },
				cluster: func(TencentServerlessTarget) (kubernetes.Interface, error) { return client, nil },
				disk:    func(context.Context, string, string) (*serverlessDisk, error) { return nil, nil },
			}
			volume := StorageVolume{ProviderRequestID: "claim-uid", ProviderResourceID: "disk-bssd", ProviderData: map[string]string{"pv": "pv-bssd"}}
			if _, err = provider.ArchiveVolume(ctx, in, volume); err == nil {
				t.Fatal("first attempt must await provider evidence")
			}
			_, err = client.CoreV1().PersistentVolumeClaims("workspaces").Get(ctx, in.Name(), metav1.GetOptions{})
			if tt.deletes {
				if !apierrors.IsNotFound(err) || cos.verifyCalls != 1 {
					t.Fatalf("PVC readback=%v verify calls=%d", err, cos.verifyCalls)
				}
				got, err := provider.ArchiveVolume(ctx, in, volume)
				if err != nil || got != fact {
					t.Fatalf("archive replay=(%+v,%v)", got, err)
				}
			} else if err != nil {
				t.Fatalf("unverified archive removed original claim: %v", err)
			}
		})
	}
}

func TestServerlessArchiveKeyRejectsCrossWorkspaceAndTraversal(t *testing.T) {
	if _, err := WorkspaceArchiveKey("", "tenant", "workspace", "../other", ".tar.zst"); !errors.Is(err, ErrLaunchStageBindingConflict) {
		t.Fatalf("traversal error=%v", err)
	}
	if err := ValidateWorkspaceArchiveKey("", "tenant", "workspace", "tenants/other/workspaces/workspace/archives/action.tar.zst", ".tar.zst"); !errors.Is(err, ErrLaunchStageBindingConflict) {
		t.Fatalf("cross-tenant object error=%v", err)
	}
}
