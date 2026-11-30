package tkeapply

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"opl-cloud/services/internal/protectedresource"
)

// StopWorkspacePods scales all owned component deployments down. It checks
// the namespace again, including pods whose controller was already deleted.
func (p *Executor) StopWorkspacePods(ctx context.Context, accountID, workspaceID string) (bool, error) {
	return p.workspacePodsAbsent(ctx, accountID, workspaceID, true)
}

func (p *Executor) PodsAbsent(ctx context.Context, accountID, workspaceID string) (bool, error) {
	return p.workspacePodsAbsent(ctx, accountID, workspaceID, false)
}

func (p *Executor) workspacePodsAbsent(ctx context.Context, accountID, workspaceID string, stop bool) (bool, error) {
	if accountID == "" || workspaceID == "" {
		return false, ErrInputInvalid
	}
	if err := p.clusterAccessError(); err != nil {
		return false, err
	}
	found, err := p.listApplicationResources(ctx, workspacePodSelector(accountID, workspaceID))
	if err != nil {
		return false, err
	}
	for _, dep := range found.Deployments {
		if dep.Spec.Replicas != nil && *dep.Spec.Replicas == 0 {
			continue
		}
		if !stop {
			return false, nil
		}
		if dep.Spec.Template.Spec.NodeSelector["node.kubernetes.io/instance-type"] != "eklet" {
			return false, fmt.Errorf("workspace_super_node_deployment_mismatch")
		}
		if err = p.Client.ScaleDeployment(ctx, dep.Name, 0, protectedresource.Target{}); err != nil {
			return false, err
		}
	}
	if stop {
		return p.workspacePodsAbsent(ctx, accountID, workspaceID, false)
	}
	for _, pod := range found.Pods {
		if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
			return false, nil
		}
	}
	return true, nil
}

func workspacePodSelector(accountID, workspaceID string) string {
	return labels.Set{
		"oplcloud.cn/account-id":   k8sCostLabelValue(accountID),
		"oplcloud.cn/workspace-id": k8sCostLabelValue(workspaceID),
	}.String()
}

// DeleteSuperNodeWorkspace removes the stopped Workspace's application objects.
// The caller continues volume and Gateway Secret retirement at their owners.
func (p *Executor) DeleteSuperNodeWorkspace(ctx context.Context, accountID, workspaceID string) (bool, error) {
	absent, err := p.StopWorkspacePods(ctx, accountID, workspaceID)
	if err != nil || !absent {
		return false, err
	}
	found, err := p.listApplicationResources(ctx, workspacePodSelector(accountID, workspaceID))
	if err != nil {
		return false, err
	}
	var refs []ResourceRef
	add := func(kind string, meta metav1.ObjectMeta) error {
		if meta.UID == "" || meta.Name == "" {
			return ErrLaunchStageBindingConflict
		}
		refs = append(refs, ResourceRef{Kind: kind, Name: meta.Name, UID: meta.UID})
		return nil
	}
	for _, item := range found.Deployments {
		if item.Spec.Template.Spec.NodeSelector["node.kubernetes.io/instance-type"] != "eklet" ||
			item.Spec.Template.Spec.NodeSelector["kubernetes.io/hostname"] != "" {
			return false, ErrLaunchStageBindingConflict
		}
		if err = add("deployment", item.ObjectMeta); err != nil {
			return false, err
		}
	}
	for _, item := range found.Services {
		if err = add("service", item.ObjectMeta); err != nil {
			return false, err
		}
	}
	for _, item := range found.NetworkPolicies {
		if err = add("networkpolicy", item.ObjectMeta); err != nil {
			return false, err
		}
	}
	for _, item := range found.Secrets {
		if err = add("secret", item.ObjectMeta); err != nil {
			return false, err
		}
	}
	for _, item := range found.ConfigMaps {
		if err = add("configmap", item.ObjectMeta); err != nil {
			return false, err
		}
	}
	if len(refs) == 0 {
		return len(found.ReplicaSets) == 0 && len(found.Pods) == 0, nil
	}
	if err = p.Client.DeleteResources(ctx, refs, protectedresource.Target{}); err != nil {
		return false, err
	}
	return false, nil
}
