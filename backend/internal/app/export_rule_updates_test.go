package app

import "context"

// FollowRuleUpdates lets a test follow rule updates without a store behind them.
func FollowRuleUpdates(s *RegulatoryChangeService, ctx context.Context, views []RecommendationView) error { //nolint:revive // the service comes first, as in the method
	return s.followRuleUpdates(ctx, views)
}
