package agentcoreruntime

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol"

	"github.com/loaapp/arbor/domain"
)

// NewClient is the SDK's control-plane client on the default credential chain.
func NewClient(ctx context.Context, profile, region string) (*bedrockagentcorecontrol.Client, error) {
	var opts []func(*config.LoadOptions) error
	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, domain.New("auth.unauthenticated", "no AWS configuration: "+err.Error()).WithCause(err)
	}
	if cfg.Region == "" {
		return nil, domain.Invalid("no AWS region: give --region or set AWS_REGION", domain.FieldDetail("region", "required", "the region of the runtime"))
	}
	return bedrockagentcorecontrol.NewFromConfig(cfg), nil
}
