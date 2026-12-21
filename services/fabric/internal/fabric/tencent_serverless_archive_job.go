package fabric

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"opl-cloud/services/internal/tkeapply"
)

func (p *TencentServerlessProvider) ArchiveVolume(ctx context.Context, in ServerlessVolumeIntent, volume StorageVolume, attempt *ArchiveAttempt) (ArchiveFact, error) {
	if err := p.mutationAllowed(); err != nil {
		return ArchiveFact{}, err
	}
	absent, err := p.PodsAbsent(ctx, in, false)
	if err != nil || !absent {
		return ArchiveFact{}, firstNonNil(err, ErrServerlessPending)
	}
	key, err := WorkspaceArchiveKey(in.Placement.Target.COSPrefix, in.TenantID, in.WorkspaceID, in.ActionID, ".tar.zst")
	if err != nil {
		return ArchiveFact{}, err
	}
	store, err := p.cos(in.Placement.Target)
	if err != nil {
		return ArchiveFact{}, err
	}
	head, err := store.Head(ctx, key)
	headAt := time.Now().UnixMilli()
	if errors.Is(err, ErrArchiveAbsent) {
		live, readErr := p.ReadVolume(ctx, in)
		if readErr != nil || live.ProviderResourceID != volume.ProviderResourceID || live.ProviderRequestID != volume.ProviderRequestID {
			return ArchiveFact{}, firstNonNil(readErr, ErrLaunchStageBindingConflict)
		}
		if err = p.archiveJob(ctx, in, volume.Zone, "archive", ArchiveFact{Key: key}, false); err != nil {
			return ArchiveFact{}, err
		}
		head, err = store.Head(ctx, key)
		headAt = time.Now().UnixMilli()
	} else if err == nil {
		// Observe the original job if present. A running worker may still hold
		// the PVC despite the object having become visible.
		err = p.archiveJob(ctx, in, volume.Zone, "archive", ArchiveFact{Key: key}, true)
	}
	fact := head.ArchiveFact
	if err != nil || head.Status != http.StatusOK || !fact.Valid() || fact.Key != key {
		return ArchiveFact{}, firstNonNil(err, ErrArchiveIntegrity)
	}
	if attempt == nil || volume.ProviderResourceID == "" || volume.ProviderRequestID == "" || volume.ProviderData["pv"] == "" {
		return ArchiveFact{}, ErrLaunchStageBindingConflict
	}
	observations := &attempt.Observations
	if *observations != (ArchiveObservations{}) &&
		(observations.ObjectKey != key || observations.ContentSHA256 != fact.SHA256 || observations.SizeBytes != fact.SizeBytes ||
			observations.DiskID != volume.ProviderResourceID || observations.PVCUID != volume.ProviderRequestID || observations.PVName != volume.ProviderData["pv"]) {
		return ArchiveFact{}, ErrLaunchStageBindingConflict
	}
	// Reuse verification only across the immediate SQL checkpoint in this RPC
	// when COS still identifies the same object. A new RPC verifies the body again.
	if head.ETag == "" || attempt.verifiedETag != head.ETag {
		if attempt.verifiedETag, err = store.Verify(ctx, fact); err != nil {
			return ArchiveFact{}, err
		}
	}
	if *observations == (ArchiveObservations{}) {
		*observations = ArchiveObservations{
			ObjectKey: key, ContentSHA256: fact.SHA256, SizeBytes: fact.SizeBytes, HeadStatus: head.Status,
			HeadAtMs: headAt, VerifiedAtMs: time.Now().UnixMilli(),
			DiskID: volume.ProviderResourceID, PVCUID: volume.ProviderRequestID, PVName: volume.ProviderData["pv"],
		}
		return ArchiveFact{}, ErrArchiveCheckpoint
	}
	if err = p.releaseVolume(ctx, in, volume, observations); err != nil {
		return ArchiveFact{}, err
	}
	return fact, nil
}

func (p *TencentServerlessProvider) RestoreVolume(ctx context.Context, in ServerlessVolumeIntent, fact ArchiveFact) (StorageVolume, error) {
	if err := p.mutationAllowed(); err != nil {
		return StorageVolume{}, err
	}
	store, err := p.checkArchive(ctx, in, fact)
	if err != nil {
		return StorageVolume{}, err
	}
	if _, err = store.Verify(ctx, fact); err != nil {
		return StorageVolume{}, err
	}
	volume, err := p.EnsureVolume(ctx, in)
	if err != nil {
		return StorageVolume{}, err
	}
	if err = p.archiveJob(ctx, in, volume.Zone, "restore", fact, false); err != nil {
		return StorageVolume{}, err
	}
	return p.ReadVolume(ctx, in)
}

func (p *TencentServerlessProvider) ArchiveDownload(ctx context.Context, in ServerlessVolumeIntent, fact ArchiveFact) (string, time.Time, error) {
	store, err := p.checkArchive(ctx, in, fact)
	if err != nil {
		return "", time.Time{}, err
	}
	const ttl = 15 * time.Minute
	expires := time.Now().UTC().Add(ttl)
	link, err := store.SignGET(ctx, fact.Key, ttl)
	return link, expires, err
}

func (p *TencentServerlessProvider) checkArchive(ctx context.Context, in ServerlessVolumeIntent, fact ArchiveFact) (ServerlessCOS, error) {
	if !fact.Valid() || ValidateWorkspaceArchiveKey(in.Placement.Target.COSPrefix, in.TenantID, in.WorkspaceID, fact.Key, ".tar.zst") != nil {
		return nil, ErrArchiveIntegrity
	}
	store, err := p.cos(in.Placement.Target)
	if err != nil {
		return nil, err
	}
	observed, err := store.Head(ctx, fact.Key)
	if err != nil || observed.ArchiveFact != fact {
		return nil, firstNonNil(err, ErrArchiveIntegrity)
	}
	return store, nil
}

func (p *TencentServerlessProvider) DeleteArchive(ctx context.Context, in ServerlessVolumeIntent, fact ArchiveFact) error {
	if err := p.mutationAllowed(); err != nil {
		return err
	}
	store, err := p.checkArchive(ctx, in, fact)
	if errors.Is(err, ErrArchiveAbsent) {
		return nil
	}
	if err != nil {
		return err
	}
	return store.Delete(ctx, fact.Key)
}

func (p *TencentServerlessProvider) archiveJob(ctx context.Context, in ServerlessVolumeIntent, zone, action string, fact ArchiveFact, observeOnly bool) error {
	target := in.Placement.Target
	client, err := p.cluster(target)
	if err != nil {
		return err
	}
	jobs := client.BatchV1().Jobs(target.Namespace)
	name := "opl-" + action + "-" + serverlessDigest(in.StorageID+"\x00"+in.ActionID)
	job, err := jobs.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if observeOnly {
			return ErrServerlessPending
		}
		image := p.env("OPL_CLOUD_IMAGE")
		secret := p.env("OPL_FABRIC_TENCENT_ARCHIVE_COS_SECRET_NAME")
		if !strings.Contains(image, "@sha256:") || secret == "" {
			return ErrServerlessUnavailable
		}
		annotations := in.annotations()
		annotations["oplcloud.cn/archive-input"] = serverlessDigest(fact.Key + "\x00" + fact.SHA256 + "\x00" + strconv.FormatInt(fact.SizeBytes, 10))
		scratch := *resource.NewQuantity((int64(in.Placement.Package.StorageSizeGB)+2)<<30, resource.BinarySI)
		limits := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("2Gi"), corev1.ResourceEphemeralStorage: scratch}
		env := []corev1.EnvVar{
			{Name: "OPL_ARCHIVE_BUCKET", Value: target.COSBucket}, {Name: "OPL_ARCHIVE_REGION", Value: target.COSRegion},
			{Name: "OPL_ARCHIVE_OBJECT_KEY", Value: fact.Key}, {Name: "OPL_ARCHIVE_SHA256", Value: fact.SHA256},
			{Name: "OPL_ARCHIVE_SIZE_BYTES", Value: strconv.FormatInt(fact.SizeBytes, 10)}, {Name: "RUN_TENCENT_CREATE_RELEASE_EXECUTION", Value: "1"},
		}
		for _, key := range []string{"TENCENTCLOUD_SECRET_ID", "TENCENTCLOUD_SECRET_KEY", "TENCENTCLOUD_TOKEN"} {
			env = append(env, corev1.EnvVar{Name: key, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: secret}, Key: key, Optional: ptr.To(key == "TENCENTCLOUD_TOKEN"),
			}}})
		}
		job, err = jobs.Create(ctx, &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: annotations},
			Spec: batchv1.JobSpec{
				BackoffLimit: ptr.To[int32](0), ActiveDeadlineSeconds: ptr.To[int64](3600),
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Annotations: tkeapply.SuperNodeAnnotations(tkeapply.Placement{
						CPUType:              "amd",
						AvailabilityZones:    []string{zone},
						NetworkIsolationMode: target.NetworkIsolationMode,
						PodSecurityGroupIDs:  target.PodSecurityGroupIDs,
						EgressEIPAttributes:  target.EgressEIPAttributes,
					})},
					Spec: corev1.PodSpec{
						AutomountServiceAccountToken: ptr.To(false), RestartPolicy: corev1.RestartPolicyNever,
						NodeSelector:     map[string]string{"node.kubernetes.io/instance-type": "eklet"},
						Tolerations:      []corev1.Toleration{{Key: "eks.tke.cloud.tencent.com/eklet", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}},
						ImagePullSecrets: []corev1.LocalObjectReference{{Name: p.env("OPL_IMAGE_PULL_SECRET_NAME")}},
						Containers: []corev1.Container{{
							Name: action, Image: image, Command: []string{"/usr/local/bin/opl-tencent-provisioner", "archive-worker", action}, Env: env,
							Resources:       corev1.ResourceRequirements{Requests: limits, Limits: limits},
							SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false), RunAsUser: ptr.To[int64](0)},
							VolumeMounts:    []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace", ReadOnly: action == "archive"}, {Name: "scratch", MountPath: "/scratch"}},
						}},
						Volumes: []corev1.Volume{
							{Name: "workspace", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: in.Name(), ReadOnly: action == "archive"}}},
							{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &scratch}}},
						},
					},
				},
			},
		}, metav1.CreateOptions{})
	}
	if err != nil {
		return err
	}
	for key, value := range in.annotations() {
		if job.Annotations[key] != value {
			return ErrLaunchStageBindingConflict
		}
	}
	if job.Annotations["oplcloud.cn/archive-input"] != serverlessDigest(fact.Key+"\x00"+fact.SHA256+"\x00"+strconv.FormatInt(fact.SizeBytes, 10)) {
		return ErrLaunchStageBindingConflict
	}
	for _, condition := range job.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}
		if condition.Type == batchv1.JobFailed {
			return errors.New("serverless_archive_job_failed")
		}
		if condition.Type == batchv1.JobComplete && job.Status.Active == 0 {
			return nil
		}
	}
	return ErrServerlessPending
}
