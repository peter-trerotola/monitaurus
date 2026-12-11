package testkit

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

const bufconnSize = 1024 * 1024

// GRPCServer is an in-process gRPC server reachable over an in-memory
// connection, so tests need no ports and no TLS.
type GRPCServer struct {
	// Server is the gRPC server, already serving.
	Server *grpc.Server
	// Listener is the in-memory listener backing it.
	Listener *bufconn.Listener
}

// NewGRPCServer starts a gRPC server over an in-memory listener. The register
// callback installs service implementations before serving begins; it may be
// nil for a server with no services, which is still useful for testing
// connection failures. The server is stopped when the test finishes.
func NewGRPCServer(t *testing.T, register func(*grpc.Server)) *GRPCServer {
	t.Helper()
	lis := bufconn.Listen(bufconnSize)
	srv := grpc.NewServer()
	if register != nil {
		register(srv)
	}
	go func() {
		// Serve returns when the listener closes, which Stop does.
		_ = srv.Serve(lis)
	}()
	t.Cleanup(func() {
		srv.Stop()
		_ = lis.Close()
	})
	return &GRPCServer{Server: srv, Listener: lis}
}

// Dial returns a client connection to the server. It is closed when the test
// finishes.
func (g *GRPCServer) Dial(t *testing.T) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return g.Listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("testkit: dial bufconn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}
