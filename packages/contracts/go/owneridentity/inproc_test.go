package owneridentity

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

func TestInProcTransportGRPCAndAuthInfo(t *testing.T) {
	transport := NewInProcTransport()
	ln, err := transport.Listen(Tenant.Service())
	if err != nil {
		t.Fatalf("listen inproc: %v", err)
	}
	defer ln.Close()

	if _, err := transport.Listen(Tenant.Service()); err == nil {
		t.Fatal("expected duplicate inproc listener registration to fail")
	}

	serverCreds, err := (TLSConfig{AllowInsecureLocal: true, InProc: transport}).ServerCredentials(Tenant.Service())
	if err != nil {
		t.Fatalf("server credentials: %v", err)
	}

	var observedAuth InProcAuthInfo
	srv := grpc.NewServer(
		grpc.Creds(serverCreds),
		grpc.ChainUnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			p, ok := peer.FromContext(ctx)
			if !ok {
				return nil, status.Error(codes.Unauthenticated, "missing peer")
			}
			ai, ok := p.AuthInfo.(InProcAuthInfo)
			if !ok {
				return nil, status.Error(codes.Unauthenticated, "missing inproc auth info")
			}
			observedAuth = ai
			return handler(ctx, req)
		}),
	)
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, hs)
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()

	dialOpts, err := (TLSConfig{InProc: transport}).DialOptions(Workspace.Service(), Tenant.Service(), "0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("dial options: %v", err)
	}
	conn, err := grpc.NewClient("127.0.0.1:8187", dialOpts...)
	if err != nil {
		t.Fatalf("grpc new client: %v", err)
	}
	defer conn.Close()

	resp, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("health check failed: %v", err)
	}
	if resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("status=%v want SERVING", resp.GetStatus())
	}
	if observedAuth.Caller != Workspace.Service() {
		t.Fatalf("observed caller=%s want %s", observedAuth.Caller, Workspace.Service())
	}

	// Verify an un-tagged TCP connection hitting the same ServerCredentials does NOT receive InProcAuthInfo.
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("tcp listen: %v", err)
	}
	defer tcpLn.Close()
	go func() { _ = srv.Serve(tcpLn) }()

	tcpConn, err := grpc.NewClient(tcpLn.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("tcp dial: %v", err)
	}
	defer tcpConn.Close()
	if _, err := healthpb.NewHealthClient(tcpConn).Check(context.Background(), &healthpb.HealthCheckRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated over raw insecure TCP without InProcAuthInfo, got %v", err)
	}
}

func TestInProcPipeLargeConcurrentTransferAndDeadlines(t *testing.T) {
	c1, c2 := newInProcPipePair(inprocAddr("inproc://a"), inprocAddr("inproc://b"))
	defer c1.Close()
	defer c2.Close()

	payload := bytes.Repeat([]byte("opl-cloud-inproc-"), 40*1024) // >640 KiB (> 256 KiB ring)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := c1.Write(payload); err != nil {
			t.Errorf("write large payload: %v", err)
		}
	}()

	got := make([]byte, len(payload))
	read := 0
	for read < len(payload) {
		n, err := c2.Read(got[read:])
		if err != nil {
			t.Fatalf("read failed at %d: %v", read, err)
		}
		read += n
	}
	wg.Wait()
	if !bytes.Equal(got, payload) {
		t.Fatal("large payload mismatch")
	}

	if err := c2.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	buf := make([]byte, 16)
	if _, err := c2.Read(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	_ = c2.SetReadDeadline(time.Time{})

	if err := c1.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := c1.Write([]byte("after-close")); err == nil {
		t.Fatal("expected error writing to closed conn")
	}
	// Double Close must be safe and idempotent.
	if err := c1.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

func TestInProcTransportCancelAndPoolRaceSafety(t *testing.T) {
	transport := NewInProcTransport()
	ln, err := transport.Listen(Tenant.Service())
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := transport.Dial(canceled, Workspace.Service(), Tenant.Service()); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 32)
				if n, err := c.Read(buf); err == nil && n > 0 {
					_, _ = c.Write(buf[:n])
				}
			}(conn)
		}
	}()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				conn, err := transport.Dial(context.Background(), Workspace.Service(), Tenant.Service())
				if err != nil {
					t.Errorf("dial: %v", err)
					return
				}
				msg := []byte("ping")
				if _, err := conn.Write(msg); err != nil {
					_ = conn.Close()
					t.Errorf("write: %v", err)
					return
				}
				buf := make([]byte, len(msg))
				if _, err := conn.Read(buf); err != nil {
					_ = conn.Close()
					t.Errorf("read: %v", err)
					return
				}
				_ = conn.Close()
				_ = conn.Close()
			}
		}()
	}
	wg.Wait()
	_ = ln.Close()
	<-done

	if _, err := transport.Dial(context.Background(), Workspace.Service(), Tenant.Service()); err == nil {
		t.Fatal("expected dial to closed listener to fail")
	}
}

func TestOutboundIdentityFastPathAndIsolation(t *testing.T) {
	const owner = "workspace"
	const token = "0123456789abcdef0123456789abcdef"

	empty := outboundIdentity(context.Background(), owner, token)
	if got := metadata.ValueFromOutgoingContext(empty, PeerHeader); len(got) != 1 || got[0] != owner {
		t.Fatalf("peer=%v want [%s]", got, owner)
	}
	if got := metadata.ValueFromOutgoingContext(empty, TokenHeader); len(got) != 1 || got[0] != token {
		t.Fatalf("token=%v want [%s]", got, token)
	}

	// Matching outgoing metadata reuses the exact context without reallocating.
	same := outboundIdentity(empty, owner, token)
	if same != empty {
		t.Fatal("expected matching outbound identity context to be reused")
	}

	// Conflicting metadata is overwritten without mutating the caller's map.
	origMD := metadata.Pairs(PeerHeader, "build", TokenHeader, "stale", "x-req", "1")
	base := metadata.NewOutgoingContext(context.Background(), origMD)
	updated := outboundIdentity(base, owner, token)
	if got := metadata.ValueFromOutgoingContext(updated, PeerHeader); len(got) != 1 || got[0] != owner {
		t.Fatalf("updated peer=%v want [%s]", got, owner)
	}
	if got := metadata.ValueFromOutgoingContext(updated, TokenHeader); len(got) != 1 || got[0] != token {
		t.Fatalf("updated token=%v want [%s]", got, token)
	}
	if got := metadata.ValueFromOutgoingContext(updated, "x-req"); len(got) != 1 || got[0] != "1" {
		t.Fatalf("x-req lost: %v", got)
	}
	if origMD.Get(PeerHeader)[0] != "build" || origMD.Get(TokenHeader)[0] != "stale" {
		t.Fatal("caller metadata map was mutated")
	}
}
