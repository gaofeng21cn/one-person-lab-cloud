package identity

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

func TestIngestCompanionServiceUsageReportMemory(t *testing.T) {
	ctx := ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF)
	svc := &Service{grantSigner: &GrantSigner{}, memCatalogRows: map[string]ServiceCatalogEntry{
		"demo_service":  {TelemetryTokenSHA256: hash("fixture-token")},
		"other_service": {TelemetryTokenSHA256: hash("fixture-other-token")},
	}}
	end := time.Date(2026, 12, 7, 16, 5, 0, 0, time.UTC)
	req := &api.IngestCompanionServiceUsageReportRpcRequest{
		ServiceId: "demo_service", ReporterId: "reporter-1", BearerToken: "fixture-token",
		WindowStart: timestamppb.New(end.Add(-15 * time.Minute)), WindowEnd: timestamppb.New(end),
		Records: []*api.CompanionServiceUsageRecord{
			{ActorId: "actor-1", SessionCount: 2, ClientActiveSeconds: 100},
			{ActorId: "actor-1", SessionCount: 3, HostOnlineSeconds: 500, LastUsedAt: timestamppb.New(end.Add(-time.Minute))},
			{ActorId: "actor-2"},
		},
	}
	if _, err := svc.IngestCompanionServiceUsageReport(t.Context(), req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("untrusted peer received %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*api.IngestCompanionServiceUsageReportRpcRequest)
		code   codes.Code
	}{
		{"other service", func(r *api.IngestCompanionServiceUsageReportRpcRequest) { r.ServiceId = "other_service" }, codes.Unauthenticated},
		{"bad service id", func(r *api.IngestCompanionServiceUsageReportRpcRequest) { r.ServiceId = "DEMO" }, codes.InvalidArgument},
		{"reporter whitespace", func(r *api.IngestCompanionServiceUsageReportRpcRequest) { r.ReporterId += " " }, codes.InvalidArgument},
		{"long reporter", func(r *api.IngestCompanionServiceUsageReportRpcRequest) { r.ReporterId = strings.Repeat("a", 129) }, codes.InvalidArgument},
		{"missing timestamp", func(r *api.IngestCompanionServiceUsageReportRpcRequest) { r.WindowEnd = nil }, codes.InvalidArgument},
		{"too many records", func(r *api.IngestCompanionServiceUsageReportRpcRequest) {
			r.Records = make([]*api.CompanionServiceUsageRecord, 1001)
		}, codes.InvalidArgument},
		{"actor whitespace", func(r *api.IngestCompanionServiceUsageReportRpcRequest) { r.Records[0].ActorId = " actor-1" }, codes.InvalidArgument},
		{"session overflow", func(r *api.IngestCompanionServiceUsageReportRpcRequest) { r.Records[0].SessionCount = 100001 }, codes.InvalidArgument},
		{"negative client duration", func(r *api.IngestCompanionServiceUsageReportRpcRequest) { r.Records[0].ClientActiveSeconds = -1 }, codes.InvalidArgument},
		{"host duration overflow", func(r *api.IngestCompanionServiceUsageReportRpcRequest) {
			r.Records[0].HostOnlineSeconds = 86400*32 + 1
		}, codes.InvalidArgument},
		{"invalid activity timestamp", func(r *api.IngestCompanionServiceUsageReportRpcRequest) {
			r.Records[0].LastUsedAt = &timestamppb.Timestamp{Nanos: -1}
		}, codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := proto.Clone(req).(*api.IngestCompanionServiceUsageReportRpcRequest)
			tc.mutate(bad)
			if _, err := svc.IngestCompanionServiceUsageReport(ctx, bad); status.Code(err) != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
	for i, source := range []string{"reporter-1", "reporter-1", "reporter-2"} {
		req.ReporterId = source
		response, err := svc.IngestCompanionServiceUsageReport(ctx, req)
		if err != nil || !response.GetAccepted() || response.GetDeduplicated() != (i == 1) {
			t.Fatalf("valid report returned %v", err)
		}
	}
	key := serviceUsageKey{"2026-12-08", "demo_service", "actor-1"}
	delta := svc.serviceTelemetry.memDaily[key]
	if len(svc.serviceTelemetry.memDaily) != 1 || len(svc.serviceTelemetry.memReportBatches) != 2 ||
		delta.sessionCount != 10 || delta.clientActiveSeconds != 200 || delta.hostOnlineSeconds != 1000 ||
		!delta.firstUsedAt.Equal(end.Add(-time.Minute)) || !delta.lastUsedAt.Equal(end) {
		t.Fatalf("unexpected accumulated rows: %+v", svc.serviceTelemetry.memDaily)
	}
}
