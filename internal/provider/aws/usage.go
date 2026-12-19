package aws

import (
	"context"

	awsmw "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/smithy-go/middleware"

	"github.com/steamedeo/cloudlume/internal/provider"
)

var _ provider.Metered = (*Provider)(nil)

// SetRecorder makes every client created from now on report its calls.
func (p *Provider) SetRecorder(r provider.CallRecorder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recorder = r
}

// countCalls reports every request of a client to rec. loadConfig installs
// it, so no service has to count its own.
func countCalls(rec provider.CallRecorder, account string) func(*middleware.Stack) error {
	return func(stack *middleware.Stack) error {
		// Innermost, so inside the retry loop: each attempt is a request.
		err := stack.Deserialize.Add(middleware.DeserializeMiddlewareFunc("cloudlumeCountCalls",
			func(ctx context.Context, in middleware.DeserializeInput, next middleware.DeserializeHandler) (middleware.DeserializeOutput, middleware.Metadata, error) {
				rec.RecordCalls("aws", account, awsmw.GetServiceID(ctx), 1, 0)
				return next.HandleDeserialize(ctx, in)
			}), middleware.After)
		if err != nil {
			return err
		}
		// GetMetricData is the one call billed by what it asks for.
		return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("cloudlumeCountMetrics",
			func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
				if q, ok := in.Parameters.(*cloudwatch.GetMetricDataInput); ok {
					rec.RecordCalls("aws", account, cloudwatch.ServiceID, 0, len(q.MetricDataQueries))
				}
				return next.HandleInitialize(ctx, in)
			}), middleware.After)
	}
}
