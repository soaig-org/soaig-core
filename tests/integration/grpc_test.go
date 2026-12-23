//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	grpcstatus "google.golang.org/grpc/status"
)

// callee is a gRPC service. canceled receives a value when a client leaves.
type callee struct {
	grpc_testing.UnimplementedTestServiceServer
	canceled chan struct{}
}

// UnaryCall fails on demand, and otherwise gives back what it received.
func (c *callee) UnaryCall(ctx context.Context, r *grpc_testing.SimpleRequest) (*grpc_testing.SimpleResponse, error) {
	if wanted := r.GetResponseStatus(); wanted != nil {
		return nil, grpcstatus.Error(codes.Code(wanted.GetCode()), wanted.GetMessage()) // #nosec G115 -- a code of the test
	}
	received, _ := metadata.FromIncomingContext(ctx)
	method, _ := grpc.Method(ctx)
	_ = grpc.SetTrailer(ctx, metadata.Pairs("method", method))
	return &grpc_testing.SimpleResponse{
		Payload:  r.GetPayload(),
		Hostname: strings.Join(received.Get(":authority"), ","),
		Username: strings.Join(received.Get("x-consumer-name"), ","),
		ServerId: strings.Join(received.Get("x-forwarded-port"), ","),
		// The credentials that the service received.
		OauthScope: strings.Join(received.Get("authorization"), ","),
	}, nil
}

func (c *callee) StreamingInputCall(stream grpc_testing.TestService_StreamingInputCallServer) error {
	var size int
	for {
		message, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return stream.SendAndClose(&grpc_testing.StreamingInputCallResponse{AggregatedPayloadSize: int32(size)}) // #nosec G115 -- a few megabytes
		}
		if err != nil {
			return err
		}
		size += len(message.GetPayload().GetBody())
	}
}

// FullDuplexCall answers each message as it comes.
func (c *callee) FullDuplexCall(stream grpc_testing.TestService_FullDuplexCallServer) error {
	for {
		message, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			c.canceled <- struct{}{}
			return err
		}
		if err := stream.Send(&grpc_testing.StreamingOutputCallResponse{Payload: message.GetPayload()}); err != nil {
			return err
		}
	}
}

// serveGRPC starts a gRPC server that the gateway can call.
func serveGRPC(t *testing.T, service *callee) (host, port string, checks *health.Server) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	checks = health.NewServer()
	grpc_testing.RegisterTestServiceServer(server, service)
	grpc_health_v1.RegisterHealthServer(server, checks)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	if host, err = os.Hostname(); err != nil {
		t.Fatal(err)
	}
	if _, port, err = net.SplitHostPort(listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	return host, port, checks
}

func connect(t *testing.T, address, authority string, security credentials.TransportCredentials) *grpc.ClientConn {
	t.Helper()
	connection, err := grpc.NewClient(address, grpc.WithTransportCredentials(security), grpc.WithAuthority(authority))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return connection
}

func dial(t *testing.T, address, authority string, security credentials.TransportCredentials) grpc_testing.TestServiceClient {
	t.Helper()
	return grpc_testing.NewTestServiceClient(connect(t, address, authority, security))
}

func dialGateway(t *testing.T, authority string) grpc_testing.TestServiceClient {
	t.Helper()
	return dial(t, strings.TrimPrefix(gateway, "http://"), authority, insecure.NewCredentials())
}

func payload(size int) *grpc_testing.Payload { return &grpc_testing.Payload{Body: make([]byte, size)} }

func expect(t *testing.T, err error, code codes.Code, message string) {
	t.Helper()
	if grpcstatus.Code(err) != code || grpcstatus.Convert(err).Message() != message {
		t.Errorf("got %v, want %s: %s", err, code, message)
	}
}

func TestGRPC(t *testing.T) {
	service := &callee{canceled: make(chan struct{}, 1)}
	name, port, _ := serveGRPC(t, service)
	host := workspace(t, `
services:
  - {name: calls, protocol: grpc, host: `+name+`, port: `+port+`, read_timeout: 1000}
  - {name: down, protocol: grpc, host: echo, port: 1}
  - {name: web, host: echo, port: 8080}
routes:
  - {name: calls, service: calls, hosts: [HOST], paths: [/grpc.testing.TestService]}
  - {name: unary, service: calls, hosts: [HOST], paths: [/grpc.testing.TestService/UnaryCall]}
  - {name: down, service: down, hosts: [down.HOST]}
  - {name: web, service: web, hosts: [web.HOST]}
consumers: [{name: app}]
keys: [{name: app, consumer: app, sha256: 2c70e12b7a0646f92279f427c7b38e7334d8e5389cff167a1dc30e73f826b683}]
plugins:
  - {name: key, plugin: key-auth, route: unary}
  - {name: metrics, plugin: prometheus}
`)
	caller := dialGateway(t, host)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	withKey := metadata.AppendToOutgoingContext(ctx, "x-api-key", "key")

	t.Run("one answer", func(t *testing.T) {
		var trailer metadata.MD
		answer, err := caller.UnaryCall(withKey, &grpc_testing.SimpleRequest{Payload: payload(3 << 20)}, grpc.Trailer(&trailer))
		if err != nil {
			t.Fatal(err)
		}
		if len(answer.GetPayload().GetBody()) != 3<<20 || answer.GetUsername() != "app" {
			t.Errorf("got %d bytes for %q", len(answer.GetPayload().GetBody()), answer.GetUsername())
		}
		if answer.GetHostname() != name+":"+port {
			t.Errorf("the service was called as %q", answer.GetHostname())
		}
		if answer.GetServerId() != "80" {
			t.Errorf("the client called port %q", answer.GetServerId())
		}
		if got := trailer.Get("method"); len(got) != 1 || got[0] != grpc_testing.TestService_UnaryCall_FullMethodName {
			t.Errorf("trailer %v", got)
		}
	})
	t.Run("errors", func(t *testing.T) {
		wanted := &grpc_testing.EchoStatus{Code: int32(codes.FailedPrecondition), Message: "déjà payé"}
		_, err := caller.UnaryCall(withKey, &grpc_testing.SimpleRequest{ResponseStatus: wanted})
		expect(t, err, codes.FailedPrecondition, "déjà payé")
		_, err = caller.UnaryCall(ctx, &grpc_testing.SimpleRequest{})
		expect(t, err, codes.Unauthenticated, "An API key is required.")
		_, err = dialGateway(t, "nobody.test").UnaryCall(ctx, &grpc_testing.SimpleRequest{})
		expect(t, err, codes.Unimplemented, "No route matches this request.")
		_, err = dialGateway(t, "down."+host).UnaryCall(ctx, &grpc_testing.SimpleRequest{})
		expect(t, err, codes.Unavailable, "The upstream service cannot be reached.")
		_, err = dialGateway(t, "web."+host).UnaryCall(ctx, &grpc_testing.SimpleRequest{})
		expect(t, err, codes.Unimplemented, "This service does not speak gRPC.")
		if response, body := send(t, "down."+host, "GET", "/", "", nil); response.StatusCode != 415 || !strings.Contains(body, "grpc_required") {
			t.Errorf("without gRPC: got %d, %s", response.StatusCode, body)
		}
	})
	t.Run("encoded paths", func(t *testing.T) {
		connection := connect(t, strings.TrimPrefix(gateway, "http://"), host, insecure.NewCredentials())
		invoke := func(path string) error {
			return connection.Invoke(withKey, path, &grpc_testing.SimpleRequest{}, &grpc_testing.SimpleResponse{})
		}
		if err := invoke("/grpc.testing.TestService/%55naryCall"); err != nil {
			t.Error(err)
		}
		expect(t, invoke("/grpc.testing.TestService/a%2Fb%20c"), codes.InvalidArgument,
			"The path of a gRPC call must name a method, without encoded characters.")
	})
	t.Run("stream of the client", func(t *testing.T) {
		stream, err := caller.StreamingInputCall(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Above SOAIG_BODY_SIZE_CEILING, which does not concern streams.
		const messages, size = 110, 1 << 20
		for range messages {
			if err := stream.Send(&grpc_testing.StreamingInputCallRequest{Payload: payload(size)}); err != nil {
				t.Fatal(err)
			}
		}
		if answer, err := stream.CloseAndRecv(); err != nil || answer.GetAggregatedPayloadSize() != messages*size {
			t.Errorf("got %v, %v", answer, err)
		}
	})
	t.Run("stream in both directions", func(t *testing.T) {
		conversation, leave := context.WithCancel(ctx)
		stream, err := caller.FullDuplexCall(conversation)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 3 {
			said := []byte{byte(i)}
			if err := stream.Send(&grpc_testing.StreamingOutputCallRequest{Payload: &grpc_testing.Payload{Body: said}}); err != nil {
				t.Fatal(err)
			}
			if answer, err := stream.Recv(); err != nil || !bytes.Equal(answer.GetPayload().GetBody(), said) {
				t.Fatalf("got %v, %v, want %v", answer, err, said)
			}
		}
		leave()
		select {
		case <-service.canceled:
		case <-time.After(5 * time.Second):
			t.Error("the service does not know that the client left")
		}
	})
	t.Run("silence", func(t *testing.T) {
		stream, err := caller.FullDuplexCall(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(&grpc_testing.StreamingOutputCallRequest{Payload: payload(1)})
		_, _ = stream.Recv()
		start := time.Now()
		if _, err := stream.Recv(); err == nil || time.Since(start) > 5*time.Second {
			t.Errorf("read_timeout did not end the stream: %v after %s", err, time.Since(start))
		}
	})
	t.Run("TLS", func(t *testing.T) {
		public := credentials.NewTLS(&tls.Config{ServerName: host, InsecureSkipVerify: true}) // #nosec G402 -- certificate of the test stack
		if _, err := dial(t, os.Getenv("SOAIG_HTTPS_ADDRESS"), host, public).UnaryCall(withKey, &grpc_testing.SimpleRequest{}); err != nil {
			t.Error(err)
		}
	})
	t.Run("metrics", func(t *testing.T) {
		time.Sleep(1500 * time.Millisecond) // the workers share their counters every second
		_, metrics := call(t, "GET", status+"/metrics", "", nil)
		for _, want := range []string{`route="unary",status="400"}`, `route="unary",status="401"}`, `route="down",status="502"}`} {
			if !strings.Contains(metrics, want) {
				t.Errorf("no %s", want)
			}
		}
	})
}

func TestGRPCHealthChecks(t *testing.T) {
	name, port, _ := serveGRPC(t, &callee{})
	other, otherPort, checks := serveGRPC(t, &callee{})
	checks.SetServingStatus("", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	workspace(t, `
upstreams:
  - name: calls
    targets: [{host: `+name+`, port: `+port+`}, {host: `+other+`, port: `+otherPort+`}]
    health_check: {protocol: grpc, interval: 1, timeout: 1, healthy_after: 1, unhealthy_after: 1}
services: [{name: calls, protocol: grpc, host: calls.test, upstream: calls}]
routes: [{name: all, service: calls, hosts: [HOST]}]
`)
	// eventually waits until the metrics show the result for both servers.
	eventually := func(second string) {
		t.Helper()
		var metrics string
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			_, metrics = call(t, "GET", status+"/metrics", "", nil)
			if strings.Contains(metrics, `target="`+name+":"+port+`"} 1`) && strings.Contains(metrics, `target="`+other+":"+otherPort+`"} `+second) {
				return
			}
		}
		t.Fatalf("the second server should be %s in:\n%s", second, metrics)
	}
	eventually("0")
	checks.SetServingStatus("", grpc_health_v1.HealthCheckResponse_SERVING)
	eventually("1")
}
