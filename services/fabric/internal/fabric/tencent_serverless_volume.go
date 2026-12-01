package fabric

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"opl-cloud/services/internal/tkeapply"
)

const serverlessDiskType = "CLOUD_BSSD"
const serverlessCharge = "POSTPAID_BY_HOUR"

type ServerlessVolumeIntent struct {
	Placement                                  ServerlessPlacement
	TenantID, WorkspaceID, StorageID, ActionID string
}

func (in ServerlessVolumeIntent) Name() string {
	return "opl-bssd-" + serverlessDigest(in.StorageID)
}

func (in ServerlessVolumeIntent) annotations() map[string]string {
	return map[string]string{
		"opl_account_id":               in.Placement.AccountID,
		"opl_workspace_id":             in.WorkspaceID,
		"opl_resource_id":              in.StorageID,
		"oplcloud.cn/fabric-target-id": in.Placement.Target.ID,
	}
}

func (p *TencentServerlessProvider) checkStorageClass(ctx context.Context, client kubernetes.Interface, target TencentServerlessTarget) (*storagev1.StorageClass, error) {
	if _, err := client.CoreV1().Namespaces().Get(ctx, target.Namespace, metav1.GetOptions{}); err != nil {
		return nil, err
	}
	class, err := client.StorageV1().StorageClasses().Get(ctx, target.StorageClass, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	var diskType string
	for key, value := range class.Parameters {
		switch strings.ToLower(key) {
		case "type", "disktype":
			if diskType != "" && diskType != value {
				return nil, ErrProviderPlanInvalid
			}
			diskType = value
		case "paymode", "diskchargetype":
			if value != serverlessCharge {
				return nil, ErrProviderPlanInvalid
			}
		case "cdcid", "devicemapper", "devices":
			return nil, ErrProviderPlanInvalid
		}
	}
	// Tencent CBS CSI defaults to POSTPAID_BY_HOUR when paymode is omitted.
	if class.Provisioner != tencentCBSCSIDriver || diskType != serverlessDiskType || class.ReclaimPolicy == nil ||
		*class.ReclaimPolicy != corev1.PersistentVolumeReclaimDelete ||
		(class.VolumeBindingMode != nil && *class.VolumeBindingMode != storagev1.VolumeBindingImmediate) {
		return nil, errors.New("serverless_storage_class_requires_immediate_postpaid_bssd_with_delete_reclaim")
	}
	return class, nil
}

func (p *TencentServerlessProvider) EnsureVolume(ctx context.Context, in ServerlessVolumeIntent) (StorageVolume, error) {
	if err := p.mutationAllowed(); err != nil {
		return StorageVolume{}, err
	}
	client, err := p.cluster(in.Placement.Target)
	if err != nil {
		return StorageVolume{}, err
	}
	if _, err = p.checkStorageClass(ctx, client, in.Placement.Target); err != nil {
		return StorageVolume{}, err
	}
	claims := client.CoreV1().PersistentVolumeClaims(in.Placement.Target.Namespace)
	_, err = claims.Get(ctx, in.Name(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		class := in.Placement.Target.StorageClass
		_, err = claims.Create(ctx, &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: in.Name(), Annotations: in.annotations(), Labels: map[string]string{
				"oplcloud.cn/storage-id": k8sCostLabelValue(in.StorageID),
			}},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &class,
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceStorage: *resource.NewQuantity(int64(in.Placement.Package.StorageSizeGB)<<30, resource.BinarySI),
				}},
			},
		}, metav1.CreateOptions{})
	}
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return StorageVolume{}, err
	}
	return p.ReadVolume(ctx, in)
}

func (p *TencentServerlessProvider) ReadVolume(ctx context.Context, in ServerlessVolumeIntent) (StorageVolume, error) {
	client, err := p.cluster(in.Placement.Target)
	if err != nil {
		return StorageVolume{}, err
	}
	claim, err := client.CoreV1().PersistentVolumeClaims(in.Placement.Target.Namespace).Get(ctx, in.Name(), metav1.GetOptions{})
	if err != nil {
		return StorageVolume{}, err
	}
	for key, value := range in.annotations() {
		if value == "" || claim.Annotations[key] != value {
			return StorageVolume{}, ErrLaunchStageBindingConflict
		}
	}
	request := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if claim.UID == "" || claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != in.Placement.Target.StorageClass ||
		request.Value() != int64(in.Placement.Package.StorageSizeGB)<<30 {
		return StorageVolume{}, ErrLaunchStageBindingConflict
	}
	if claim.DeletionTimestamp != nil || claim.Status.Phase != corev1.ClaimBound || claim.Spec.VolumeName == "" {
		return StorageVolume{}, ErrServerlessPending
	}
	pv, err := client.CoreV1().PersistentVolumes().Get(ctx, claim.Spec.VolumeName, metav1.GetOptions{})
	if err != nil {
		return StorageVolume{}, err
	}
	if pv.Spec.ClaimRef == nil || pv.Spec.ClaimRef.UID != claim.UID || pv.Spec.ClaimRef.Namespace != claim.Namespace ||
		pv.Spec.ClaimRef.Name != claim.Name || pv.Spec.CSI == nil || pv.Spec.CSI.Driver != tencentCBSCSIDriver ||
		!strings.HasPrefix(pv.Spec.CSI.VolumeHandle, "disk-") || pv.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
		return StorageVolume{}, ErrLaunchStageBindingConflict
	}
	disk, err := p.disk(ctx, in.Placement.Target.Region, pv.Spec.CSI.VolumeHandle)
	if err != nil {
		return StorageVolume{}, err
	}
	if disk == nil || disk.Size != uint64(in.Placement.Package.StorageSizeGB) || !slices.Contains(in.Placement.Target.Zones, disk.Zone) {
		return StorageVolume{}, ErrLaunchStageBindingConflict
	}
	return StorageVolume{
		ID: in.StorageID, AccountID: in.Placement.AccountID, WorkspaceID: in.WorkspaceID,
		Status: "ready", Provider: TencentServerlessProviderName, ProviderResourceID: pv.Spec.CSI.VolumeHandle,
		ProviderRequestID: string(claim.UID), SizeGB: int(in.Placement.Package.StorageSizeGB), Zone: disk.Zone,
		StorageClass: in.Placement.Target.StorageClass, DiskType: serverlessDiskType,
		ProviderData: map[string]string{"pvc": claim.Name, "pv": pv.Name},
	}, nil
}

// The CSI Delete reclaim path sends the disk release. Subsequent attempts read
// the original PV and CBS ID and report success only after both are absent.
func (p *TencentServerlessProvider) ReleaseVolume(ctx context.Context, in ServerlessVolumeIntent, volume StorageVolume) error {
	return p.releaseVolume(ctx, in, volume, nil)
}

func (p *TencentServerlessProvider) releaseVolume(ctx context.Context, in ServerlessVolumeIntent, volume StorageVolume, observations *ArchiveObservations) error {
	if err := p.mutationAllowed(); err != nil {
		return err
	}
	client, err := p.cluster(in.Placement.Target)
	if err != nil {
		return err
	}
	claims := client.CoreV1().PersistentVolumeClaims(in.Placement.Target.Namespace)
	claim, err := claims.Get(ctx, in.Name(), metav1.GetOptions{})
	if err == nil {
		if claim.UID == "" || string(claim.UID) != volume.ProviderRequestID || claim.Spec.VolumeName != volume.ProviderData["pv"] {
			return ErrLaunchStageBindingConflict
		}
		for key, value := range in.annotations() {
			if value == "" || claim.Annotations[key] != value {
				return ErrLaunchStageBindingConflict
			}
		}
		if claim.DeletionTimestamp == nil {
			requestedAt := time.Now().UnixMilli()
			err = claims.Delete(ctx, claim.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &claim.UID}})
			if observations != nil && observations.ReleaseRequestedAtMs == 0 {
				observations.ReleaseRequestedAtMs = requestedAt
				if err == nil {
					observations.ReleaseAcknowledgedAtMs = time.Now().UnixMilli()
				}
			}
			if err != nil && !apierrors.IsNotFound(err) {
				return err
			}
		}
		return ErrServerlessPending
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	if volume.ProviderData["pv"] == "" || volume.ProviderResourceID == "" {
		return ErrLaunchStageBindingConflict
	}
	_, err = client.CoreV1().PersistentVolumes().Get(ctx, volume.ProviderData["pv"], metav1.GetOptions{})
	if err == nil {
		return ErrServerlessPending
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	disk, err := p.disk(ctx, in.Placement.Target.Region, volume.ProviderResourceID)
	if err != nil {
		return err
	}
	if disk != nil {
		return ErrServerlessPending
	}
	if observations != nil && observations.DiskAbsentAtMs == 0 {
		observations.DiskAbsentAtMs = time.Now().UnixMilli()
	}
	return nil
}

func (p *TencentServerlessProvider) PodsAbsent(ctx context.Context, in ServerlessVolumeIntent, stop bool) (bool, error) {
	if stop {
		if err := p.mutationAllowed(); err != nil {
			return false, err
		}
	}
	executor, err := p.podExecutor(in)
	if err != nil {
		return false, err
	}
	if stop {
		return executor.StopWorkspacePods(ctx, in.Placement.AccountID, in.WorkspaceID)
	}
	return executor.PodsAbsent(ctx, in.Placement.AccountID, in.WorkspaceID)
}

func (p *TencentServerlessProvider) DeleteWorkspaceRuntimeObjects(ctx context.Context, in ServerlessVolumeIntent) (bool, error) {
	if err := p.mutationAllowed(); err != nil {
		return false, err
	}
	executor, err := p.podExecutor(in)
	if err != nil {
		return false, err
	}
	return executor.DeleteSuperNodeWorkspace(ctx, in.Placement.AccountID, in.WorkspaceID)
}

func (p *TencentServerlessProvider) podExecutor(in ServerlessVolumeIntent) (*tkeapply.Executor, error) {
	client, err := p.cluster(in.Placement.Target)
	if err != nil {
		return nil, err
	}
	return &tkeapply.Executor{
		Client:       tkeapply.NewClientsetCluster(client, in.Placement.Target.Namespace),
		Installation: tkeapply.Installation{Namespace: in.Placement.Target.Namespace},
	}, nil
}
