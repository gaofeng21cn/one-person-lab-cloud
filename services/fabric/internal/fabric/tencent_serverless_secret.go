package fabric

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (p *TencentServerlessProvider) secretTarget(id string) (TencentServerlessTarget, error) {
	if id == "" && len(p.profile.Targets) == 1 {
		return p.profile.Targets[0], nil
	}
	return p.Target(id)
}

func readServerlessSecret(secret *corev1.Secret, workspace, account string) (GatewaySecret, error) {
	raw := secret.Data["opl_gateway_api_key"]
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if secret.UID == "" || len(raw) == 0 || secret.Name != gatewaySecretName(workspace) || secret.Type != corev1.SecretTypeOpaque ||
		secret.Labels["app.kubernetes.io/name"] != "opl-gateway-secret" ||
		secret.Annotations["oplcloud.cn/workspace-id"] != workspace || secret.Annotations["oplcloud.cn/account-id"] != account ||
		secret.Annotations["oplcloud.cn/secret-fingerprint"] != "sha256:"+digest ||
		secret.Annotations["oplcloud.cn/secret-version"] != digest[:16] {
		return GatewaySecret{}, ErrLaunchStageBindingConflict
	}
	return GatewaySecret{SecretRef: secret.Name, Version: digest[:16], Fingerprint: "sha256:" + digest}, nil
}

func (p *TencentServerlessProvider) ConfirmManagedSecret(ctx context.Context, targetID string, in GatewaySecretInput) (GatewaySecret, error) {
	target, err := p.secretTarget(targetID)
	if err != nil {
		return GatewaySecret{}, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(in.GatewayAPIKey)))
	if in.WorkspaceID == "" || in.AccountID == "" || in.WorkspaceAPIKeyID <= 0 || in.GatewayAPIKey == "" || in.Fingerprint != "sha256:"+digest {
		return GatewaySecret{}, ErrLaunchStageBindingConflict
	}
	client, err := p.cluster(target)
	if err != nil {
		return GatewaySecret{}, err
	}
	name := gatewaySecretName(in.WorkspaceID)
	secrets := client.CoreV1().Secrets(target.Namespace)
	desired := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name,
		Labels: map[string]string{"app.kubernetes.io/name": "opl-gateway-secret"},
		Annotations: map[string]string{"oplcloud.cn/workspace-id": in.WorkspaceID, "oplcloud.cn/account-id": in.AccountID,
			"oplcloud.cn/workspace-api-key-id": strconv.FormatInt(in.WorkspaceAPIKeyID, 10),
			"oplcloud.cn/secret-fingerprint":   in.Fingerprint, "oplcloud.cn/secret-version": digest[:16]}},
		Type: corev1.SecretTypeOpaque, Data: map[string][]byte{"opl_gateway_api_key": []byte(in.GatewayAPIKey)}}
	current, err := secrets.Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		_, err = secrets.Create(ctx, desired, metav1.CreateOptions{})
	case err == nil:
		observed, readErr := readServerlessSecret(current, in.WorkspaceID, in.AccountID)
		if readErr != nil {
			return GatewaySecret{}, readErr
		}
		keyID := strconv.FormatInt(in.WorkspaceAPIKeyID, 10)
		if observed.Fingerprint == in.Fingerprint && current.Annotations["oplcloud.cn/workspace-api-key-id"] == keyID {
			return observed, nil
		}
		current.Annotations, current.Data = desired.Annotations, desired.Data
		_, err = secrets.Update(ctx, current, metav1.UpdateOptions{})
	}
	if err != nil {
		return GatewaySecret{}, ErrServerlessUnavailable
	}
	current, err = secrets.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return GatewaySecret{}, ErrServerlessUnavailable
	}
	result, err := readServerlessSecret(current, in.WorkspaceID, in.AccountID)
	if err != nil || result.Fingerprint != in.Fingerprint ||
		current.Annotations["oplcloud.cn/workspace-api-key-id"] != strconv.FormatInt(in.WorkspaceAPIKeyID, 10) {
		return GatewaySecret{}, ErrLaunchStageBindingConflict
	}
	return result, nil
}

func (p *TencentServerlessProvider) BindWorkspaceApplicationSecret(ctx context.Context, targetID string, in SecretBindInput) (SecretBindResult, error) {
	target, err := p.secretTarget(targetID)
	if err != nil {
		return SecretBindResult{}, err
	}
	if in.AccountID == "" || in.WorkspaceID == "" || in.SecretRef != gatewaySecretName(in.WorkspaceID) {
		return SecretBindResult{}, ErrLaunchStageBindingConflict
	}
	client, err := p.cluster(target)
	if err != nil {
		return SecretBindResult{}, err
	}
	secret, err := client.CoreV1().Secrets(target.Namespace).Get(ctx, in.SecretRef, metav1.GetOptions{})
	if err != nil {
		return SecretBindResult{}, ErrServerlessUnavailable
	}
	live, err := readServerlessSecret(secret, in.WorkspaceID, in.AccountID)
	if err != nil || in.Fingerprint != "" && live.Fingerprint != in.Fingerprint {
		return SecretBindResult{}, ErrLaunchStageBindingConflict
	}
	return SecretBindResult{SecretRef: live.SecretRef, Fingerprint: live.Fingerprint, Version: live.Version}, nil
}

func (p *TencentServerlessProvider) UpsertGatewaySecret(ctx context.Context, in GatewaySecretInput) (GatewaySecret, error) {
	return p.ConfirmManagedSecret(ctx, "", in)
}

func (p *TencentServerlessProvider) DeleteManagedSecret(ctx context.Context, in ServerlessVolumeIntent) error {
	if err := p.mutationAllowed(); err != nil {
		return err
	}
	client, err := p.cluster(in.Placement.Target)
	if err != nil {
		return err
	}
	secrets := client.CoreV1().Secrets(in.Placement.Target.Namespace)
	name := gatewaySecretName(in.WorkspaceID)
	secret, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = readServerlessSecret(secret, in.WorkspaceID, in.Placement.AccountID); err != nil {
		return err
	}
	err = secrets.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &secret.UID}})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return ErrServerlessPending
}
