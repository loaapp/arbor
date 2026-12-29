package telemetry_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/telemetry"
)

// An app's span is exported under the app's service.name, every other
// resource attribute kept; a span about no app keeps the node's service.
func TestAnAppsSpansAreExportedUnderTheAppsService(t *testing.T) {
	res, err := resource.New(context.Background(), resource.WithAttributes(semconv.ServiceName("arbor"), attribute.String("host.name", "h1")))
	require.NoError(t, err)
	sink := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res), sdktrace.WithSyncer(telemetry.AppServiceExporter(sink)))
	ctx := context.Background()
	tr := tp.Tracer("t")
	for _, app := range []string{"support", "support", "rpg"} {
		_, s := tr.Start(ctx, "arbor.turn.step", oteltrace.WithAttributes(telemetry.KeyBundleApp.String(app)))
		s.End()
	}
	_, s := tr.Start(ctx, "arbor.claim")
	s.End()

	spans := sink.GetSpans()
	require.Len(t, spans, 4)
	svc := func(i int) string {
		v, _ := spans[i].Resource.Set().Value(semconv.ServiceNameKey)
		return v.AsString()
	}
	assert.Equal(t, []string{"support", "support", "rpg", "arbor"}, []string{svc(0), svc(1), svc(2), svc(3)})
	for i := range spans {
		v, ok := spans[i].Resource.Set().Value("host.name")
		assert.True(t, ok)
		assert.Equal(t, "h1", v.AsString())
	}
	// the attribute stays on the span
	assert.Contains(t, spans[0].Attributes, telemetry.KeyBundleApp.String("support"))
}
