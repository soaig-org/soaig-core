package syncserver

import (
	"context"
	"encoding/json"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

const monthLayout = "2006-01"

// ReportCosts saves the calls that have a price, and their tokens. The answer tells the gateway that it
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
	if !costs.GetBudgets() {
		return &syncpb.CostsSaved{}, nil
	}
	spent, err := s.spent(ctx, node.Cluster)
	if err != nil {
		s.Logger.Error("cannot read the budgets", "data_plane", node.Name, "error", err)
		return nil, status.Error(codes.Unavailable, "the budgets cannot be read now")
	}
	return &syncpb.CostsSaved{Budgets: spent}, nil
}

// spent tells a gateway what every one of them spent this month. It holds the report that
// was just saved.
func (s *Server) spent(ctx context.Context, cluster string) ([]byte, error) {
	month := time.Now().UTC().Format(monthLayout)
	budgets, err := s.Store.CostBudgets(ctx, month, cluster)
	if err != nil {
		return nil, err
	}
	amounts := map[string]json.Number{}
	for _, budget := range budgets {
		name := budget.ID
		if budget.EachConsumer {
			name += "/" + budget.Consumer
		}
		amounts[name] = budget.Spent
	}
	return json.Marshal(map[string]any{"month": month, "spent": amounts})
}
