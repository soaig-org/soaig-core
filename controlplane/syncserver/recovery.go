package syncserver

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/guard"
)

// Recovery makes a panic end the call of one gateway. Without it, gRPC lets the whole
// control plane stop.
func Recovery(logger *slog.Logger) []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.UnaryInterceptor(func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handle grpc.UnaryHandler) (answer any, err error) {
			err = recovered(logger, info.FullMethod, func() error {
				answer, err = handle(ctx, request)
				return err
			})
			return answer, err
		}),
		grpc.StreamInterceptor(func(service any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handle grpc.StreamHandler) error {
			return recovered(logger, info.FullMethod, func() error { return handle(service, stream) })
		}),
	}
}

// recovered hides the details of a panic from the gateway.
func recovered(logger *slog.Logger, name string, run func() error) error {
	err := guard.Call(logger, name, run)
	if errors.Is(err, guard.ErrPanic) {
		return status.Error(codes.Internal, "the control plane hit an unexpected error")
	}
	return err
}
