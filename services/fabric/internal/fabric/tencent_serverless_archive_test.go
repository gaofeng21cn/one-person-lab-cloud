package fabric

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	cosapi "github.com/tencentyun/cos-go-sdk-v5"
	"io"
	"k8s.io/apimachinery/pkg/runtime"
	ktesting "k8s.io/client-go/testing"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func (c *archiveCOSFixture) Head(context.Context, string) (ArchiveHead, error) {
	return ArchiveHead{ArchiveFact: c.head, Status: 200, ETag: "object-v1"}, c.headErr
}
func (c *archiveCOSFixture) Verify(context.Context, ArchiveFact) (string, error) {
	c.verifyCalls++
	return "object-v1", c.verifyErr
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
		lostResponse       bool
	}{
		{name: "COS unknown", headErr: ErrServerlessUnavailable, job: batchv1.JobComplete},
		{name: "SHA mismatch", verifyErr: ErrArchiveIntegrity, job: batchv1.JobComplete},
		{name: "previous job missing"},
		{name: "job failed", job: batchv1.JobFailed},
		{name: "confirmed archive", job: batchv1.JobComplete, deletes: true},
		{name: "delete succeeded response lost", job: batchv1.JobComplete, deletes: true, lostResponse: true},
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
			attempt := &ArchiveAttempt{}
			if tt.lostResponse {
				client.PrependReactor("delete", "persistentvolumeclaims", func(action ktesting.Action) (bool, runtime.Object, error) {
					deleteAction := action.(ktesting.DeleteAction)
					err := client.Tracker().Delete(action.GetResource(), action.GetNamespace(), deleteAction.GetName())
					if err != nil {
						t.Fatal(err)
					}
					return true, nil, io.ErrUnexpectedEOF
				})
			}
			if _, err = provider.ArchiveVolume(ctx, in, volume, attempt); err == nil {
				t.Fatal("first attempt must await provider evidence")
			}
			if tt.deletes {
				if !errors.Is(err, ErrArchiveCheckpoint) || attempt.Observations.VerifiedAtMs < attempt.Observations.HeadAtMs || attempt.Observations.HeadAtMs == 0 || attempt.Observations.HeadStatus != 200 {
					t.Fatalf("unusable checkpoint: %+v, %v", attempt.Observations, err)
				}
				if _, readErr := client.CoreV1().PersistentVolumeClaims("workspaces").Get(ctx, in.Name(), metav1.GetOptions{}); readErr != nil {
					t.Fatal(readErr)
				}
				changed := volume
				changed.ProviderResourceID = "disk-replaced"
				if _, err = provider.ArchiveVolume(ctx, in, changed, attempt); !errors.Is(err, ErrLaunchStageBindingConflict) {
					t.Fatalf("unbound disk: %v", err)
				}
				_, err = provider.ArchiveVolume(ctx, in, volume, attempt)
				if tt.lostResponse && !errors.Is(err, io.ErrUnexpectedEOF) || !tt.lostResponse && !errors.Is(err, ErrServerlessPending) {
					t.Fatalf("delete readback=%v", err)
				}
			}
			_, err = client.CoreV1().PersistentVolumeClaims("workspaces").Get(ctx, in.Name(), metav1.GetOptions{})
			if tt.deletes {
				if !apierrors.IsNotFound(err) || cos.verifyCalls != 1 {
					t.Fatalf("PVC readback=%v verify calls=%d", err, cos.verifyCalls)
				}
				first := attempt.Observations
				if first.DiskID != volume.ProviderResourceID || first.ReleaseRequestedAtMs == 0 || (first.ReleaseAcknowledgedAtMs == 0) != tt.lostResponse || first.DiskAbsentAtMs != 0 {
					t.Fatalf("release facts=%+v", first)
				}
				replay := &ArchiveAttempt{Observations: first}
				got, err := provider.ArchiveVolume(ctx, in, volume, replay)
				if err != nil || got != fact || replay.Observations.HeadAtMs != first.HeadAtMs || replay.Observations.ReleaseRequestedAtMs != first.ReleaseRequestedAtMs || replay.Observations.DiskAbsentAtMs == 0 || cos.verifyCalls != 2 {
					t.Fatalf("archive replay=(%+v,%v)", got, err)
				}
				// If the process died after the DELETE but before saving the result, only the
				// pre-release verification survives. A later absence cannot reconstruct the send.
				first.ReleaseRequestedAtMs, first.ReleaseAcknowledgedAtMs = 0, 0
				recovered := &ArchiveAttempt{Observations: first}
				if _, err := provider.ArchiveVolume(ctx, in, volume, recovered); err != nil || recovered.Observations.ReleaseRequestedAtMs != 0 || recovered.Observations.ReleaseAcknowledgedAtMs != 0 || recovered.Observations.DiskAbsentAtMs == 0 {
					t.Fatalf("recovered=%+v, error=%v", recovered.Observations, err)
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
	if _, err := WorkspaceArchiveKey("", "tenant", "workspace", ":archive", ".tar.zst"); !errors.Is(err, ErrLaunchStageBindingConflict) {
		t.Fatalf("leading colon error=%v", err)
	}
	if err := ValidateWorkspaceArchiveKey("", "tenant", "workspace", "tenants/other/workspaces/workspace/archives/action.tar.zst", ".tar.zst"); !errors.Is(err, ErrLaunchStageBindingConflict) {
		t.Fatalf("cross-tenant object error=%v", err)
	}
	if err := ValidateWorkspaceArchiveKey("workspace-archives", "tenant_1", "workspace_1", "workspace-archives/tenants/tenant_1/workspaces/workspace_1/archives/op_123:archive.tar.zst", ".tar.zst"); !errors.Is(err, ErrLaunchStageBindingConflict) {
		t.Fatalf("raw colon object key error=%v", err)
	}
}

func TestServerlessArchiveKeyNormalizesActionColonAndArchives(t *testing.T) {
	actionID := "op_d0481ea29336f74c53beec63f1a4d233:archive"
	key, err := WorkspaceArchiveKey("workspace-archives", "tenant_1", "workspace_1", actionID, ".tar.zst")
	if err != nil {
		t.Fatalf("WorkspaceArchiveKey(%q) unexpected error: %v", actionID, err)
	}
	want := "workspace-archives/tenants/tenant_1/workspaces/workspace_1/archives/op_d0481ea29336f74c53beec63f1a4d233-archive.tar.zst"
	if key != want {
		t.Fatalf("key = %q, want %q", key, want)
	}
	if !uniqueServerlessPath(key) {
		t.Fatalf("normalized key %q failed uniqueServerlessPath", key)
	}
	if err := ValidateWorkspaceArchiveKey("workspace-archives", "tenant_1", "workspace_1", key, ".tar.zst"); err != nil {
		t.Fatalf("ValidateWorkspaceArchiveKey(%q) unexpected error: %v", key, err)
	}

	ctx := context.Background()
	in := ServerlessVolumeIntent{
		Placement: ServerlessPlacement{
			Target:    TencentServerlessTarget{ID: "target", Region: "na-siliconvalley", Namespace: "opl-cloud", COSPrefix: "workspace-archives"},
			AccountID: "account",
		},
		TenantID: "tenant_1", WorkspaceID: "workspace_1", StorageID: "volume_1", ActionID: actionID,
	}
	fact := ArchiveFact{Key: key, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SizeBytes: 12}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: "opl-cloud", Name: in.Name(), UID: "claim-uid", Annotations: in.annotations()},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-bssd"},
	}
	jobAnnotation := in.annotations()
	jobAnnotation["oplcloud.cn/archive-input"] = serverlessDigest(key + "\x00\x000")
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "opl-archive-" + serverlessDigest(in.StorageID+"\x00"+in.ActionID), Namespace: "opl-cloud", Annotations: jobAnnotation},
		Status:     batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}},
	}
	client := fake.NewSimpleClientset(pvc, job)
	cos := &archiveCOSFixture{head: fact}
	provider := &TencentServerlessProvider{
		env: func(k string) string {
			if k == "RUN_TENCENT_CREATE_RELEASE_EXECUTION" {
				return "1"
			}
			return ""
		},
		cos:     func(TencentServerlessTarget) (ServerlessCOS, error) { return cos, nil },
		cluster: func(TencentServerlessTarget) (kubernetes.Interface, error) { return client, nil },
		disk:    func(context.Context, string, string) (*serverlessDisk, error) { return nil, nil },
	}
	volume := StorageVolume{ProviderRequestID: "claim-uid", ProviderResourceID: "disk-bssd", ProviderData: map[string]string{"pv": "pv-bssd"}}
	attempt := &ArchiveAttempt{}
	if _, err := provider.ArchiveVolume(ctx, in, volume, attempt); !errors.Is(err, ErrArchiveCheckpoint) {
		t.Fatalf("first ArchiveVolume err=%v, want ErrArchiveCheckpoint", err)
	}
	if _, err := provider.ArchiveVolume(ctx, in, volume, attempt); !errors.Is(err, ErrServerlessPending) {
		t.Fatalf("second ArchiveVolume err=%v, want ErrServerlessPending", err)
	}
	got, err := provider.ArchiveVolume(ctx, in, volume, attempt)
	if err != nil || got != fact {
		t.Fatalf("final ArchiveVolume=(%+v, %v), want (%+v, nil)", got, err, fact)
	}
}

func TestServerlessArchiveDeletesCompletedJobAndPodBeforeReleasingPVC(t *testing.T) {
	ctx := t.Context()
	in := ServerlessVolumeIntent{
		Placement: ServerlessPlacement{
			Target:    TencentServerlessTarget{ID: "target", Region: "na-siliconvalley", Namespace: "opl-cloud", COSPrefix: "workspace-archives"},
			AccountID: "account",
		},
		TenantID: "tenant_1", WorkspaceID: "workspace_1", StorageID: "volume_1", ActionID: "op_1:archive",
	}
	key, err := WorkspaceArchiveKey("workspace-archives", in.TenantID, in.WorkspaceID, in.ActionID, ".tar.zst")
	if err != nil {
		t.Fatal(err)
	}
	fact := ArchiveFact{Key: key, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SizeBytes: 12}
	volume := StorageVolume{ProviderRequestID: "claim-uid", ProviderResourceID: "disk-bssd", ProviderData: map[string]string{"pv": "pv-bssd"}}
	jobName := archiveJobName(in.StorageID, in.ActionID, "archive")
	jobAnnotation := in.annotations()
	jobAnnotation["oplcloud.cn/archive-input"] = serverlessDigest(key + "\x00\x000")

	newFixture := func(podPhase corev1.PodPhase) (*TencentServerlessProvider, *fake.Clientset) {
		pvc := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Namespace: "opl-cloud", Name: in.Name(), UID: "claim-uid", Annotations: in.annotations()},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-bssd"},
		}
		job := &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: jobName, Namespace: "opl-cloud", UID: "job-uid", Annotations: jobAnnotation},
			Status:     batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}},
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: jobName + "-pod", Namespace: "opl-cloud", Labels: map[string]string{"job-name": jobName}},
			Status:     corev1.PodStatus{Phase: podPhase},
		}
		client := fake.NewSimpleClientset(pvc, job, pod)
		cos := &archiveCOSFixture{head: fact}
		provider := &TencentServerlessProvider{
			env: func(k string) string {
				if k == "RUN_TENCENT_CREATE_RELEASE_EXECUTION" {
					return "1"
				}
				return ""
			},
			cos:     func(TencentServerlessTarget) (ServerlessCOS, error) { return cos, nil },
			cluster: func(TencentServerlessTarget) (kubernetes.Interface, error) { return client, nil },
			disk:    func(context.Context, string, string) (*serverlessDisk, error) { return nil, nil },
		}
		return provider, client
	}

	t.Run("deletes completed job and succeeded pod after checkpoint", func(t *testing.T) {
		provider, client := newFixture(corev1.PodSucceeded)
		attempt := &ArchiveAttempt{}
		if _, err := provider.ArchiveVolume(ctx, in, volume, attempt); !errors.Is(err, ErrArchiveCheckpoint) {
			t.Fatalf("first ArchiveVolume err=%v, want ErrArchiveCheckpoint", err)
		}
		if _, err := client.BatchV1().Jobs("opl-cloud").Get(ctx, jobName, metav1.GetOptions{}); err != nil {
			t.Fatalf("job should exist after checkpoint: %v", err)
		}
		if _, err := client.CoreV1().Pods("opl-cloud").Get(ctx, jobName+"-pod", metav1.GetOptions{}); err != nil {
			t.Fatalf("pod should exist after checkpoint: %v", err)
		}
		if _, err := client.CoreV1().PersistentVolumeClaims("opl-cloud").Get(ctx, in.Name(), metav1.GetOptions{}); err != nil {
			t.Fatalf("pvc should exist after checkpoint: %v", err)
		}

		if _, err := provider.ArchiveVolume(ctx, in, volume, attempt); !errors.Is(err, ErrServerlessPending) {
			t.Fatalf("second ArchiveVolume err=%v, want ErrServerlessPending", err)
		}
		if _, err := client.BatchV1().Jobs("opl-cloud").Get(ctx, jobName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("job should be deleted, got err=%v", err)
		}
		if _, err := client.CoreV1().Pods("opl-cloud").Get(ctx, jobName+"-pod", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("pod should be deleted, got err=%v", err)
		}
		if _, err := client.CoreV1().PersistentVolumeClaims("opl-cloud").Get(ctx, in.Name(), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("pvc should be deleted, got err=%v", err)
		}

		replay := &ArchiveAttempt{Observations: attempt.Observations}
		got, err := provider.ArchiveVolume(ctx, in, volume, replay)
		if err != nil || got != fact || replay.Observations.DiskAbsentAtMs == 0 {
			t.Fatalf("third ArchiveVolume=(%+v, %v, diskAbsent=%d)", got, err, replay.Observations.DiskAbsentAtMs)
		}
	})

	t.Run("retains PVC while archive pod still active", func(t *testing.T) {
		provider, client := newFixture(corev1.PodRunning)
		attempt := &ArchiveAttempt{
			Observations: ArchiveObservations{
				ObjectKey: key, ContentSHA256: fact.SHA256, SizeBytes: fact.SizeBytes,
				DiskID: volume.ProviderResourceID, PVCUID: volume.ProviderRequestID, PVName: volume.ProviderData["pv"],
				HeadStatus: 200, HeadAtMs: 1000, VerifiedAtMs: 2000,
			},
		}
		if _, err := provider.ArchiveVolume(ctx, in, volume, attempt); !errors.Is(err, ErrServerlessPending) {
			t.Fatalf("ArchiveVolume err=%v, want ErrServerlessPending", err)
		}
		if _, err := client.CoreV1().PersistentVolumeClaims("opl-cloud").Get(ctx, in.Name(), metav1.GetOptions{}); err != nil {
			t.Fatalf("pvc must be retained while archive pod is active: %v", err)
		}
	})

	t.Run("retains PVC while completed archive pod is terminating", func(t *testing.T) {
		provider, client := newFixture(corev1.PodSucceeded)
		now := metav1.Now()
		pod, err := client.CoreV1().Pods("opl-cloud").Get(ctx, jobName+"-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		pod.DeletionTimestamp = &now
		if _, err := client.CoreV1().Pods("opl-cloud").Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		attempt := &ArchiveAttempt{
			Observations: ArchiveObservations{
				ObjectKey: key, ContentSHA256: fact.SHA256, SizeBytes: fact.SizeBytes,
				DiskID: volume.ProviderResourceID, PVCUID: volume.ProviderRequestID, PVName: volume.ProviderData["pv"],
				HeadStatus: 200, HeadAtMs: 1000, VerifiedAtMs: 2000,
			},
		}
		if _, err := provider.ArchiveVolume(ctx, in, volume, attempt); !errors.Is(err, ErrServerlessPending) {
			t.Fatalf("ArchiveVolume err=%v, want ErrServerlessPending while pod terminating", err)
		}
		if _, err := client.CoreV1().PersistentVolumeClaims("opl-cloud").Get(ctx, in.Name(), metav1.GetOptions{}); err != nil {
			t.Fatalf("pvc must be retained while archive pod is terminating: %v", err)
		}
	})
}

func TestServerlessArchiveJobUsesTargetEgressEIPWithoutRetention(t *testing.T) {
	const eipAttrs = `{"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR","InternetMaxBandwidthOut":50}`
	for _, tc := range []struct {
		name      string
		eip       string
		wantExist bool
	}{
		{name: "with egress EIP", eip: eipAttrs, wantExist: true},
		{name: "without egress EIP", eip: "", wantExist: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			target := TencentServerlessTarget{
				ID: "target", Namespace: "workspaces", Region: "na-siliconvalley",
				COSBucket: "workspaces-1250000000", COSRegion: "na-siliconvalley", NetworkIsolationMode: "enp",
				EgressEIPAttributes: tc.eip,
			}
			client := fake.NewSimpleClientset()
			env := map[string]string{
				"OPL_CLOUD_IMAGE":                            "registry.example/opl/cloud@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				"OPL_FABRIC_TENCENT_ARCHIVE_COS_SECRET_NAME": "archive-secret",
			}
			provider := &TencentServerlessProvider{
				cluster: func(TencentServerlessTarget) (kubernetes.Interface, error) { return client, nil },
				env:     func(key string) string { return env[key] },
			}
			in := ServerlessVolumeIntent{Placement: ServerlessPlacement{Target: target, AccountID: "account"},
				TenantID: "tenant", WorkspaceID: "workspace", StorageID: "volume", ActionID: "archive"}
			if err := provider.archiveJob(ctx, in, "na-siliconvalley-1", "archive", ArchiveFact{Key: "archive.tar.zst"}, false); !errors.Is(err, ErrServerlessPending) {
				t.Fatalf("archive creation = %v", err)
			}
			jobs, err := client.BatchV1().Jobs(target.Namespace).List(ctx, metav1.ListOptions{})
			if err != nil || len(jobs.Items) != 1 {
				t.Fatalf("archive jobs = %v, error = %v", jobs, err)
			}
			annotations := jobs.Items[0].Spec.Template.Annotations
			if got := annotations["eks.tke.cloud.tencent.com/cpu-type"]; got != "amd" {
				t.Fatalf("cpu-type = %q, want amd", got)
			}
			gotEIP, exists := annotations["eks.tke.cloud.tencent.com/eip-attributes"]
			if exists != tc.wantExist || gotEIP != tc.eip {
				t.Fatalf("eip-attributes = (%q, %v), want (%q, %v)", gotEIP, exists, tc.eip, tc.wantExist)
			}
			if _, retained := annotations["eks.tke.cloud.tencent.com/eip-claim-delete-policy"]; retained {
				t.Fatalf("archive Job must not set EIP retention policy: %v", annotations)
			}
		})
	}
}

func TestArchiveCOSObservesHeadAndVerifiedGETIdentity(t *testing.T) {
	body := "verified"
	checksum := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "8")
		w.Header().Set("x-cos-meta-size-bytes", "8")
		w.Header().Set("x-cos-meta-sha256", checksum)
		w.Header().Set("ETag", r.Method+"-etag")
		w.WriteHeader(status)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, body)
		}
	}))
	defer server.Close()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	store := &tencentServerlessCOS{client: cosapi.NewClient(&cosapi.BaseURL{BucketURL: u}, server.Client())}
	head, err := store.Head(t.Context(), "archive")
	if err != nil || head.Status != 200 || head.ETag != "HEAD-etag" || head.SHA256 != checksum {
		t.Fatalf("head=%+v err=%v", head, err)
	}
	got, err := store.Verify(t.Context(), head.ArchiveFact)
	if err != nil || got != "GET-etag" {
		t.Fatalf("GET identity=%q err=%v", got, err)
	}
	status = http.StatusPartialContent
	if _, err = store.Head(t.Context(), "archive"); !errors.Is(err, ErrArchiveIntegrity) {
		t.Fatalf("partial HEAD=%v", err)
	}
}
