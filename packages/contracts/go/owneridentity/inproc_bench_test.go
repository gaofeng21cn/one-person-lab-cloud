package owneridentity

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
)

func BenchmarkInProcTransportUnaryRPC(b *testing.B) {
	transport := NewInProcTransport()
	ln, err := transport.Listen(Tenant.Service())
	if err != nil {
		b.Fatalf("listen inproc: %v", err)
	}
	defer ln.Close()

	serverCreds, err := (TLSConfig{AllowInsecureLocal: true, InProc: transport}).ServerCredentials(Tenant.Service())
	if err != nil {
		b.Fatalf("server credentials: %v", err)
	}
	srv := grpc.NewServer(grpc.Creds(serverCreds))
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, hs)
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()

	dialOpts, err := (TLSConfig{InProc: transport}).DialOptions(Workspace.Service(), Tenant.Service(), "0123456789abcdef0123456789abcdef")
	if err != nil {
		b.Fatalf("dial options: %v", err)
	}
	conn, err := grpc.NewClient("127.0.0.1:8187", dialOpts...)
	if err != nil {
		b.Fatalf("grpc new client: %v", err)
	}
	defer conn.Close()

	client := healthpb.NewHealthClient(conn)
	ctx := context.Background()
	req := &healthpb.HealthCheckRequest{}
	if _, err := client.Check(ctx, req); err != nil {
		b.Fatalf("warmup health check: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := client.Check(ctx, req); err != nil {
			b.Fatalf("health check: %v", err)
		}
	}
}

func BenchmarkInProcTransportDialAndClose(b *testing.B) {
	transport := NewInProcTransport()
	ln, err := transport.Listen(Tenant.Service())
	if err != nil {
		b.Fatalf("listen inproc: %v", err)
	}
	defer ln.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		conn, err := transport.Dial(ctx, Workspace.Service(), Tenant.Service())
		if err != nil {
			b.Fatalf("dial: %v", err)
		}
		_ = conn.Close()
	}
	b.StopTimer()
	_ = ln.Close()
	<-done
}

func BenchmarkInProcPipeTransfer4KiB(b *testing.B) {
	c1, c2 := newInProcPipePair(inprocAddr("inproc://a"), inprocAddr("inproc://b"))
	defer c1.Close()
	defer c2.Close()

	payload := make([]byte, 4*1024)
	buf := make([]byte, 4*1024)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c1.Write(payload); err != nil {
			b.Fatalf("write: %v", err)
		}
		if _, err := c2.Read(buf); err != nil {
			b.Fatalf("read: %v", err)
		}
	}
}

func BenchmarkOutboundIdentity(b *testing.B) {
	const owner = "workspace"
	const token = "0123456789abcdef0123456789abcdef"
	b.Run("empty_ctx", func(b *testing.B) {
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = outboundIdentity(ctx, owner, token)
		}
	})
	b.Run("existing_matching", func(b *testing.B) {
		ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs(
			PeerHeader, owner,
			TokenHeader, token,
			"x-request-id", "req-123",
		))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = outboundIdentity(ctx, owner, token)
		}
	})
	b.Run("existing_other", func(b *testing.B) {
		ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs("x-request-id", "req-123"))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = outboundIdentity(ctx, owner, token)
		}
	})
}
