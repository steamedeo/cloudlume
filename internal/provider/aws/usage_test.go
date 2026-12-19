package aws

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/smithy-go/middleware"

	"github.com/steamedeo/cloudlume/internal/usage"
)

// flakyHTTP fails the first requests with a retryable error.
type flakyHTTP struct{ failures, requests int }

func (f *flakyHTTP) Do(*http.Request) (*http.Response, error) {
	f.requests++
	status := 200
	if f.requests <= f.failures {
		status = 503
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
}

func TestCountsEveryRequestAndBilledMetric(t *testing.T) {
	meter := usage.NewMeter(nil)
	web := &flakyHTTP{failures: 2}
	cfg := awssdk.Config{
		Region:     "us-east-1",
		HTTPClient: web,
		Credentials: awssdk.CredentialsProviderFunc(func(context.Context) (awssdk.Credentials, error) {
			return awssdk.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, nil
		}),
		APIOptions: []func(*middleware.Stack) error{countCalls(meter, "prod")},
		Retryer: func() awssdk.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) {
				o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
			})
		},
	}
	if _, err := lambda.NewFromConfig(cfg).ListFunctions(context.Background(), &lambda.ListFunctionsInput{}); err != nil {
		t.Fatal(err)
	}
	if got := meter.Today(); got.Calls != 3 || web.requests != 3 || got.ByService[0].Name != "Lambda" || got.ByAccount[0].Name != "prod" {
		t.Errorf("two retries make three requests: sent %d, counted %+v", web.requests, got)
	}

	_, _ = cloudwatch.NewFromConfig(cfg).GetMetricData(context.Background(), &cloudwatch.GetMetricDataInput{
		StartTime: awssdk.Time(time.Now()), EndTime: awssdk.Time(time.Now()),
		MetricDataQueries: []cwtypes.MetricDataQuery{{Id: awssdk.String("a")}, {Id: awssdk.String("b")}},
	})
	if got := meter.Today(); got.Metrics != 2 || got.Calls != web.requests {
		t.Errorf("sent %d requests for 2 metrics, counted %+v", web.requests, got)
	}
}
