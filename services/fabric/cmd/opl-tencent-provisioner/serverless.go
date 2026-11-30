package main

import (
	"slices"
	"strings"

	cbs "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cbs/v20170312"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tke "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/tke/v20180525"

	"opl-cloud/services/fabric/internal/fabric"
)

const serverlessDiskType = "CLOUD_BSSD"
const serverlessCharge = "POSTPAID_BY_HOUR"

type serverlessProvisioner interface {
	Serverless(Request, map[string]string) Response
}

func serverlessAction(action string) bool {
	switch action {
	case "serverless_capacity_preflight", "serverless_create_bssd", "serverless_delete_bssd_immediate", "serverless_describe_enp_readiness":
		return true
	default:
		return false
	}
}

func serverlessFailure(code string, retry bool) Response {
	return Response{Ok: false, ErrorCode: code, Retryable: retry}
}

func (client *tencentSDKClient) Serverless(request Request, env map[string]string) Response {
	profile, err := fabric.ParseTencentServerlessProfile(env[fabric.TencentServerlessProfileEnv])
	if err != nil || request.Region != client.region || request.Pool.ClusterId != client.clusterId {
		return serverlessFailure("serverless_target_mismatch", false)
	}
	var target fabric.TencentServerlessTarget
	for _, candidate := range profile.Targets {
		if candidate.ID == request.Pool.Id && candidate.ClusterID == client.clusterId && candidate.Region == client.region {
			target = candidate
			break
		}
	}
	if target.ID == "" {
		return serverlessFailure("serverless_target_mismatch", false)
	}
	if request.Action == "serverless_describe_enp_readiness" {
		return client.serverlessENP(target, env)
	}
	var pkg fabric.TencentServerlessPackage
	for _, candidate := range target.Packages {
		if candidate.ID == request.PackageId {
			pkg = candidate
			break
		}
	}
	if pkg.ID == "" || request.Storage.SizeGB != uint64(pkg.StorageSizeGB) || !slices.Contains(target.Zones, request.Zone) ||
		(request.Storage.DiskType != "" && request.Storage.DiskType != serverlessDiskType) {
		return serverlessFailure("serverless_storage_plan_mismatch", false)
	}
	switch request.Action {
	case "serverless_capacity_preflight":
		return client.serverlessDiskCapacity(target, pkg, request.Zone)
	case "serverless_create_bssd":
		return client.serverlessCreateDisk(request, target, pkg)
	case "serverless_delete_bssd_immediate":
		return client.serverlessDeleteDisk(request)
	}
	return serverlessFailure("serverless_action_invalid", false)
}

func (client *tencentSDKClient) serverlessENP(target fabric.TencentServerlessTarget, env map[string]string) Response {
	api, ok := client.nativeLegacyTkeClient.(interface {
		DescribeAddon(*tke.DescribeAddonRequest) (*tke.DescribeAddonResponse, error)
	})
	if !ok || target.NetworkIsolationMode != "enp" {
		return serverlessFailure("serverless_enp_unavailable", false)
	}
	req := tke.NewDescribeAddonRequest()
	name := firstNonEmpty(env["OPL_FABRIC_TENCENT_ENP_ADDON_NAME"], "tke-eni-network-policy")
	req.ClusterId, req.AddonName = &target.ClusterID, &name
	reply, err := api.DescribeAddon(req)
	if err != nil || reply == nil || reply.Response == nil || !slices.ContainsFunc(reply.Response.Addons, func(addon *tke.Addon) bool {
		return addon != nil && stringValue(addon.AddonName) == name && stringValue(addon.Phase) == "Succeeded"
	}) {
		return serverlessFailure("serverless_enp_unavailable", true)
	}
	return Response{Ok: true, Status: "ready"}
}

func (client *tencentSDKClient) serverlessDiskCapacity(target fabric.TencentServerlessTarget, pkg fabric.TencentServerlessPackage, zone string) Response {
	req := cbs.NewDescribeDiskConfigQuotaRequest()
	req.InquiryType, req.DiskChargeType, req.DiskUsage = common.StringPtr("INQUIRY_CBS_CONFIG"), common.StringPtr(serverlessCharge), common.StringPtr("DATA_DISK")
	req.DiskTypes, req.Zones = common.StringPtrs([]string{serverlessDiskType}), common.StringPtrs(target.Zones)
	reply, err := client.nativeCbsClient.DescribeDiskConfigQuota(req)
	if err != nil || reply == nil || reply.Response == nil {
		return serverlessFailure("serverless_bssd_capacity_unknown", true)
	}
	zones := map[string]bool{}
	for _, disk := range reply.Response.DiskConfigSet {
		if disk == nil || disk.Available == nil || !*disk.Available || disk.MinDiskSize == nil || disk.MaxDiskSize == nil ||
			stringValue(disk.DiskType) != serverlessDiskType || stringValue(disk.DiskChargeType) != serverlessCharge ||
			uint64(pkg.StorageSizeGB) < *disk.MinDiskSize || uint64(pkg.StorageSizeGB) > *disk.MaxDiskSize ||
			!slices.Contains(target.Zones, stringValue(disk.Zone)) {
			continue
		}
		zones[stringValue(disk.Zone)] = true
	}
	if !zones[zone] || (pkg.GPUCount > 0 && len(zones) < 2) {
		return serverlessFailure("serverless_bssd_capacity_unavailable", true)
	}
	return Response{Ok: true, Status: "available"}
}

func serverlessDiskTags(request Request) ([]*cbs.Tag, bool) {
	if request.StorageVolumeId == "" || request.Tags["opl_account_id"] == "" || request.AccountId != request.Tags["opl_account_id"] ||
		request.Tags["opl_resource_id"] != request.StorageVolumeId || len(request.StorageVolumeId) > 60 {
		return nil, false
	}
	var tags []*cbs.Tag
	for _, key := range cbsOwnershipTagKeys {
		value := request.Tags[key]
		if strings.TrimSpace(value) == "" || strings.TrimSpace(value) != value {
			return nil, false
		}
		tags = append(tags, &cbs.Tag{Key: common.StringPtr(key), Value: common.StringPtr(value)})
	}
	return tags, true
}

func (client *tencentSDKClient) serverlessCreateDisk(request Request, target fabric.TencentServerlessTarget, pkg fabric.TencentServerlessPackage) Response {
	tags, ok := serverlessDiskTags(request)
	if !ok {
		return serverlessFailure("serverless_bssd_ownership_required", false)
	}
	if request.DryRun {
		return Response{Ok: true, Status: "dry_run"}
	}
	if capacity := client.serverlessDiskCapacity(target, pkg, request.Zone); !capacity.Ok {
		return capacity
	}
	create := cbs.NewCreateDisksRequest()
	create.Placement = &cbs.Placement{Zone: &request.Zone}
	create.DiskChargeType, create.DiskType = common.StringPtr(serverlessCharge), common.StringPtr(serverlessDiskType)
	create.DiskName, create.DiskCount, create.DiskSize = &request.StorageVolumeId, common.Uint64Ptr(1), &request.Storage.SizeGB
	create.ClientToken = common.StringPtr("opl-bssd-" + stableSuffix(request.AccountId, request.StorageVolumeId, request.Tags["opl_operation_id"]))
	create.Tags = tags
	reply, err := client.nativeCbsClient.CreateDisks(create)
	if err != nil || reply == nil || reply.Response == nil || len(reply.Response.DiskIdSet) != 1 || !strings.HasPrefix(stringValue(reply.Response.DiskIdSet[0]), "disk-") {
		return serverlessFailure("serverless_bssd_create_unknown", true)
	}
	id := stringValue(reply.Response.DiskIdSet[0])
	observed, readErr := client.serverlessDiskReadback(request, id, tags)
	if readErr != nil || observed == nil {
		result := serverlessFailure("serverless_bssd_create_unknown", true)
		result.StorageVolumeId = id
		return result
	}
	return Response{Ok: true, Status: "created", StorageVolumeId: id}
}

func (client *tencentSDKClient) serverlessDiskReadback(request Request, id string, tags []*cbs.Tag) (*cbs.Disk, *Response) {
	read := cbs.NewDescribeDisksRequest()
	read.DiskIds = common.StringPtrs([]string{id})
	reply, err := client.nativeCbsClient.DescribeDisks(read)
	fail := serverlessFailure("serverless_bssd_readback_unknown", true)
	if err != nil || reply == nil || reply.Response == nil || reply.Response.TotalCount == nil {
		return nil, &fail
	}
	if *reply.Response.TotalCount == 0 && len(reply.Response.DiskSet) == 0 {
		return nil, nil
	}
	fail = serverlessFailure("serverless_bssd_ownership_mismatch", false)
	if *reply.Response.TotalCount != 1 || len(reply.Response.DiskSet) != 1 {
		return nil, &fail
	}
	disk := reply.Response.DiskSet[0]
	if disk == nil || stringValue(disk.DiskId) != id || stringValue(disk.DiskName) != request.StorageVolumeId ||
		stringValue(disk.DiskType) != serverlessDiskType || stringValue(disk.DiskChargeType) != serverlessCharge ||
		stringValue(disk.DiskUsage) != "DATA_DISK" || disk.DiskSize == nil || *disk.DiskSize != request.Storage.SizeGB ||
		disk.Placement == nil || stringValue(disk.Placement.Zone) != request.Zone {
		return nil, &fail
	}
	for _, expected := range tags {
		if !slices.ContainsFunc(disk.Tags, func(actual *cbs.Tag) bool {
			return actual != nil && stringValue(actual.Key) == stringValue(expected.Key) && stringValue(actual.Value) == stringValue(expected.Value)
		}) {
			return nil, &fail
		}
	}
	return disk, nil
}

func (client *tencentSDKClient) serverlessDeleteDisk(request Request) Response {
	tags, ok := serverlessDiskTags(request)
	id := request.Storage.Id
	if !ok || !strings.HasPrefix(id, "disk-") || id != request.Storage.ExpectedProviderResourceId {
		return serverlessFailure("serverless_bssd_ownership_required", false)
	}
	if request.DryRun {
		return Response{Ok: true, Status: "dry_run"}
	}
	disk, readErr := client.serverlessDiskReadback(request, id, tags)
	if readErr != nil {
		return *readErr
	}
	if disk == nil {
		return Response{Ok: true, Status: "absent", StorageVolumeId: id}
	}
	switch stringValue(disk.DiskState) {
	case "TERMINATING", "TORECYCLE", "RECYCLED":
		return serverlessFailure("serverless_bssd_release_pending", true)
	case "UNATTACHED":
		if disk.Attached == nil || *disk.Attached {
			return serverlessFailure("serverless_bssd_still_attached", true)
		}
	default:
		return serverlessFailure("serverless_bssd_still_attached", true)
	}
	terminate := cbs.NewTerminateDisksRequest()
	terminate.DiskIds = common.StringPtrs([]string{id})
	if _, err := client.nativeCbsClient.TerminateDisks(terminate); err != nil {
		return serverlessFailure("serverless_bssd_release_unknown", true)
	}
	disk, readErr = client.serverlessDiskReadback(request, id, tags)
	if readErr != nil {
		return *readErr
	}
	if disk != nil {
		return serverlessFailure("serverless_bssd_release_pending", true)
	}
	return Response{Ok: true, Status: "absent", StorageVolumeId: id}
}
