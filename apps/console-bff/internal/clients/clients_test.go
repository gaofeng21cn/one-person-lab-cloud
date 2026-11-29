package clients

import (
	"context"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"net"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"testing"
)

func TestEveryBFFOwnerReadPreservesUserContextAndBFFIdentity(t *testing.T) {
	session := "session-a"
	call := &api.CallContext{ActorId: "actor-a", SessionId: &session, RequestId: "request-a", Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-a"}}}}
	methods := map[string]bool{}
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, request any, info *grpc.UnaryServerInfo, _ grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		if values := md.Get(owneridentity.PeerHeader); len(values) != 1 || values[0] != owneridentity.ConsoleBFF.String() {
			t.Errorf("caller identity=%v, want console_bff", values)
		}
		typed, ok := request.(interface{ GetContext() *api.CallContext })
		if !ok || !proto.Equal(typed.GetContext(), call) {
			t.Errorf("%s lost CallContext: %+v", info.FullMethod, request)
		}
		methods[info.FullMethod] = true
		switch info.FullMethod {
		case api.WorkspaceProductService_GetWorkspace_FullMethodName:
			return &api.Workspace{}, nil
		case api.ServeProductService_ListDeployments_FullMethodName:
			query := request.(*api.ListDeploymentsRpcRequest)
			if query.GetWorkspaceId() != "workspace-a" || query.GetQueryCursor() != "deployment-cursor" || query.GetQueryLimit() != 1 {
				t.Errorf("deployment pagination lost: %v", query)
			}
			return &api.DeploymentPage{}, nil
		case api.ServeProductService_GetWorkspaceAccess_FullMethodName:
			return &api.WorkspaceAccess{}, nil
		case api.BuildProductService_GetBuild_FullMethodName:
			return &api.BuildJob{}, nil
		case api.CapabilityProductService_GetCapabilityVersion_FullMethodName:
			return &api.CapabilityVersion{}, nil
		case api.RuntimeControlProductService_ListRuntimeVersions_FullMethodName:
			return &api.RuntimeVersionPage{}, nil
		case api.GatewayProductService_GetWallet_FullMethodName:
			return &api.Wallet{Source: api.WalletSourceEnum_WALLET_SOURCE_ENUM_GATEWAY, Status: api.WalletStatusEnum_WALLET_STATUS_ENUM_AVAILABLE}, nil
		default:
			return &api.Operation{}, nil
		}
	}))
	api.RegisterWorkspaceProductServiceServer(server, &api.UnimplementedWorkspaceProductServiceServer{})
	api.RegisterServeProductServiceServer(server, &api.UnimplementedServeProductServiceServer{})
	api.RegisterBuildProductServiceServer(server, &api.UnimplementedBuildProductServiceServer{})
	api.RegisterCapabilityProductServiceServer(server, &api.UnimplementedCapabilityProductServiceServer{})
	api.RegisterGatewayProductServiceServer(server, &api.UnimplementedGatewayProductServiceServer{})
	api.RegisterRuntimeControlProductServiceServer(server, &api.UnimplementedRuntimeControlProductServiceServer{})
	api.RegisterOwnerOperationsServer(server, &api.UnimplementedOwnerOperationsServer{})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	config := Config{Addresses: map[owneridentity.Owner]string{}, Tokens: map[owneridentity.Owner]string{}, TLS: owneridentity.TLSConfig{AllowInsecureLocal: true}}
	for _, owner := range ReachableOwners() {
		config.Addresses[owner] = listener.Addr().String()
		config.Tokens[owner] = "0123456789abcdef0123456789abcdef"
	}
	client, err := Dial(config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := WithCallContext(context.Background(), call)
	if _, err := client.Workspace(ctx, "workspace-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Deployments(ctx, "workspace-a", "deployment-cursor", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := client.WorkspaceAccess(ctx, "workspace-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Build(ctx, "build-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CapabilityVersion(ctx, "version-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListRuntimeVersions(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Wallet(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Operation(ctx, owneridentity.Build, "operation-a"); err != nil {
		t.Fatal(err)
	}
	if len(methods) != 8 {
		t.Fatalf("exercised %d methods", len(methods))
	}
}

// The Tenant owner writes Operations too, and the contract's operation route
// names the writer in its path: `x-tables: ['{owner}.operations']` with `owner`
// drawn from the OperationOwner vocabulary. The Console reads one Operation from
// the owner that wrote it, so the Tenant owner has to answer its own operation
// reads on the CloudIdentity connection the BFF already holds. Without that
// client the route has no Tenant owner to reach and answers "owner
// unconfigured" instead of the owner's own row.
func TestTheTenantOwnerAnswersItsOwnOperationReads(t *testing.T) {
	session := "session-a"
	call := &api.CallContext{ActorId: "actor-a", SessionId: &session, RequestId: "request-a", Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}}}
	var reached bool
	server := grpc.NewServer()
	api.RegisterOwnerOperationsServer(server, &operationStub{read: func(_ context.Context, request *api.OwnerOperationRequest) (*api.Operation, error) {
		reached = true
		if request.GetOperationId() != "operation-a" {
			t.Errorf("operation id=%q, want operation-a", request.GetOperationId())
		}
		return &api.Operation{OperationId: "operation-a", Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_TENANT}, nil
	}})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	config := Config{
		Addresses:          map[owneridentity.Owner]string{},
		Tokens:             map[owneridentity.Owner]string{},
		TLS:                owneridentity.TLSConfig{AllowInsecureLocal: true},
		CloudIdentityAddr:  listener.Addr().String(),
		CloudIdentityToken: "0123456789abcdef0123456789abcdef",
	}
	client, err := Dial(config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	operation, err := client.Operation(WithCallContext(context.Background(), call), owneridentity.Tenant, "operation-a")
	if err != nil {
		t.Fatalf("the Tenant owner did not answer its own operation read: %v", err)
	}
	if !reached {
		t.Fatal("the Tenant owner was never reached")
	}
	if operation.GetOperationId() != "operation-a" {
		t.Fatalf("operation=%+v", operation)
	}
}

// operationStub answers the OwnerOperations read the BFF routes by owner.
type operationStub struct {
	api.UnimplementedOwnerOperationsServer
	read func(context.Context, *api.OwnerOperationRequest) (*api.Operation, error)
}

func (s *operationStub) Read(ctx context.Context, request *api.OwnerOperationRequest) (*api.Operation, error) {
	return s.read(ctx, request)
}
