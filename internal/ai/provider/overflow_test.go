package provider

import (
	"fmt"
	"testing"

	einoopenai "github.com/cloudwego/eino-ext/components/model/openai"
)

func TestContextOverflowClassification(t *testing.T) {
	for _, tc := range []struct {
		err      error
		overflow bool
	}{
		{&HTTPError{StatusCode: 400, Body: "prompt is too long: 10001 tokens"}, true},
		{fmt.Errorf("upstream: %w", &einoopenai.APIError{HTTPStatusCode: 400, Code: "context_length_exceeded"}), true},
		{&HTTPError{StatusCode: 400, Body: "max_tokens invalid"}, false},
		{&HTTPError{StatusCode: 413, Body: "file too large"}, false},
		{&HTTPError{StatusCode: 429, Body: "maximum context length"}, false},
		{nil, false},
	} {
		if IsContextOverflow(tc.err) != tc.overflow {
			t.Errorf("misclassified %v", tc.err)
		}
	}
}
