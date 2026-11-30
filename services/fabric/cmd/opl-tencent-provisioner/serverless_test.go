package main

import (
	"testing"

	cbs "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cbs/v20170312"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tke "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/tke/v20180525"

	"opl-cloud/services/fabric/internal/fabric"
)

type serverlessCBSFixture struct {
	cbsNativeAPI
	create  *cbs.CreateDisksRequest
	disk    *cbs.Disk
	deleted int
}

func (s *serverlessCBSFixture) DescribeDiskConfigQuota(r *cbs.DescribeDiskConfigQuotaRequest) (*cbs.DescribeDiskConfigQuotaResponse, error) {
	var configs []*cbs.DiskConfig
	for _, zone := range r.Zones {
		configs = append(configs, &cbs.DiskConfig{Zone: zone, DiskChargeType: r.DiskChargeType, DiskType: r.DiskTypes[0],
			Available: common.BoolPtr(true), MinDiskSize: common.Uint64Ptr(10), MaxDiskSize: common.Uint64Ptr(100)})
	}
	return &cbs.DescribeDiskConfigQuotaResponse{Response: &cbs.DescribeDiskConfigQuotaResponseParams{DiskConfigSet: configs}}, nil
}

func (s *serverlessCBSFixture) CreateDisks(r *cbs.CreateDisksRequest) (*cbs.CreateDisksResponse, error) {
	s.create = r
	id := common.StringPtr("disk-serverless-1")
	s.disk = &cbs.Disk{DiskId: id, DiskName: r.DiskName, Placement: r.Placement, DiskSize: r.DiskSize,
		DiskType: r.DiskType, DiskChargeType: r.DiskChargeType, Tags: r.Tags, DiskUsage: common.StringPtr("DATA_DISK"),
		DiskState: common.StringPtr("UNATTACHED"), Attached: common.BoolPtr(false)}
	return &cbs.CreateDisksResponse{Response: &cbs.CreateDisksResponseParams{DiskIdSet: []*string{id}}}, nil
}

func (s *serverlessCBSFixture) DescribeDisks(*cbs.DescribeDisksRequest) (*cbs.DescribeDisksResponse, error) {
	out := &cbs.DescribeDisksResponseParams{TotalCount: common.Uint64Ptr(0)}
	if s.disk != nil {
		out.TotalCount = common.Uint64Ptr(1)
		out.DiskSet = []*cbs.Disk{s.disk}
	}
	return &cbs.DescribeDisksResponse{Response: out}, nil
}

func (s *serverlessCBSFixture) TerminateDisks(*cbs.TerminateDisksRequest) (*cbs.TerminateDisksResponse, error) {
	s.deleted++
	s.disk = nil
	return &cbs.TerminateDisksResponse{}, nil
}

type serverlessENPFixture struct{ tkeLegacyAPI }

func (serverlessENPFixture) DescribeAddon(r *tke.DescribeAddonRequest) (*tke.DescribeAddonResponse, error) {
	return &tke.DescribeAddonResponse{Response: &tke.DescribeAddonResponseParams{Addons: []*tke.Addon{
		{AddonName: r.AddonName, Phase: common.StringPtr("Succeeded")},
	}}}, nil
}

func TestServerlessProvisionerUsesPostpaidBSSDAndImmediateAbsence(t *testing.T) {
	env := map[string]string{}
	for _, key := range requiredTencentEnv {
		env[key] = "fixture"
	}
	env[fabric.TencentServerlessProfileEnv] = `{"schemaVersion":1,"defaultAccountId":"account","targets":[{
		"id":"target","region":"ap-guangzhou","clusterId":"cls-one","namespace":"workspaces","storageClass":"bssd",
		"zones":["ap-guangzhou-3","ap-guangzhou-4"],"networkIsolationMode":"enp","cosBucket":"archive-123","cosRegion":"ap-guangzhou",
		"packages":[{"id":"air-2c4g-30g","cpuType":"amd","cpu":2,"memoryGb":4,"storageSizeGb":30,"billingMode":"SERVERLESS_CEILING"}]
	}]}`
	cbsClient := &serverlessCBSFixture{}
	client := &tencentSDKClient{region: "ap-guangzhou", clusterId: "cls-one", nativeCbsClient: cbsClient, nativeLegacyTkeClient: serverlessENPFixture{}}
	request := Request{Region: "ap-guangzhou", Zone: "ap-guangzhou-3", Pool: ComputePoolInput{Id: "target", ClusterId: "cls-one"},
		PackageId: "air-2c4g-30g", AccountId: "account", StorageVolumeId: "volume-one", Storage: StorageInput{SizeGB: 30},
		Tags: map[string]string{"opl_account_id": "account", "opl_workspace_id": "workspace", "opl_resource_id": "volume-one", "opl_operation_id": "operation"}}
	for _, action := range []string{"serverless_capacity_preflight", "serverless_create_bssd", "serverless_delete_bssd_immediate", "serverless_describe_enp_readiness"} {
		request.Action = action
		if got := handleWithClient(request, env, client); got.Ok || got.ErrorCode != "live_mutation_flag_required" {
			t.Fatalf("%s admission=%+v", action, got)
		}
	}
	env["RUN_TENCENT_CREATE_RELEASE_EXECUTION"] = "1"
	for _, action := range []string{"serverless_describe_enp_readiness", "serverless_capacity_preflight", "serverless_create_bssd"} {
		request.Action = action
		if got := handleWithClient(request, env, client); !got.Ok {
			t.Fatalf("%s response=%+v", action, got)
		}
	}
	if cbsClient.create == nil || stringValue(cbsClient.create.DiskChargeType) != serverlessCharge ||
		stringValue(cbsClient.create.DiskType) != serverlessDiskType || stringValue(cbsClient.create.ClientToken) == "" ||
		cbsClient.create.DiskChargePrepaid != nil {
		t.Fatalf("create request=%+v", cbsClient.create)
	}
	request.Action = "serverless_delete_bssd_immediate"
	request.Storage.Id, request.Storage.ExpectedProviderResourceId = "disk-serverless-1", "disk-serverless-1"
	cbsClient.disk.DiskChargeType = common.StringPtr("PREPAID")
	if got := handleWithClient(request, env, client); got.Ok || cbsClient.deleted != 0 {
		t.Fatalf("prepaid deletion=%+v calls=%d", got, cbsClient.deleted)
	}
	cbsClient.disk.DiskChargeType = common.StringPtr(serverlessCharge)
	for range 2 {
		if got := handleWithClient(request, env, client); !got.Ok || got.Status != "absent" {
			t.Fatalf("release=%+v", got)
		}
	}
	if cbsClient.deleted != 1 {
		t.Fatalf("TerminateDisks calls=%d", cbsClient.deleted)
	}
}
