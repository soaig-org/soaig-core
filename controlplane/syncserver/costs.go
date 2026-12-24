package syncserver

import (
	"context"
	"encoding/json"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// ReportCosts saves the calls that have a price. The answer tells the gateway that it
// may forget them.
func (s *Server) ReportCosts(ctx context.Context, costs *syncpb.Costs) (*syncpb.CostsSaved, error) {
	identity, err := s.identify(ctx)
	if err != nil {
		return nil, err
	}
	node, err := identity.join(&syncpb.Hello{Cluster: costs.GetCluster(), InstanceId: costs.GetInstanceId()})
	if err != nil {
		return nil, err
	}
	if costs.GetRun() == "" || !json.Valid(costs.GetItems()) {
		return nil, status.Error(codes.InvalidArgument, "costs need a run and a JSON list")
	}
	err = s.Store.SaveCosts(ctx, store.CostReport{
		Gateway: node.Name, Cluster: node.Cluster, Run: costs.GetRun(), Sequence: costs.GetSequence(), Items: costs.GetItems(),
	})
	if err != nil {
		s.Logger.Error("cannot save the costs", "data_plane", node.Name, "error", err)
		return nil, status.Error(codes.Unavailable, "the costs cannot be saved now")
	}
	return &syncpb.CostsSaved{}, nil
}
