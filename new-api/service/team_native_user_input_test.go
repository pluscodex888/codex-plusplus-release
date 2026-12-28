package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTeamNativeUserInputTextKeepsExactFeedbackBoundaries(t *testing.T) {
	for _, test := range []struct{ name, raw, want string }{
		{"native text and formatting", `[{"type":"text","text":"请改这里：黄鹂","text_elements":[{"text":"not the input"}]},{"type":"localImage","path":"fixture.png"},{"type":"text","text":"第二段"}]`, "请改这里：黄鹂\n第二段"},
		{"plain string", `"原输入"`, "原输入"},
		{"responses user", `[{"role":"user","content":[{"type":"input_text","text":"来自用户"}]},{"role":"assistant","content":"ignore this"}]`, "来自用户"},
		{"native media has no fabricated feedback", `[{"type":"localImage","path":"fixture.png","text":"not a text part"}]`, ""},
		{"message media has no fabricated feedback", `[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]}]`, ""},
		{"mixed role and native", `[{"role":"assistant","type":"text","text":"ignore"},{"role":"tool","type":"text","text":"ignore"},{"type":"text","text":"actual"}]`, "actual"},
	} {
		t.Run(test.name, func(t *testing.T) {
			actual, err := expertUserTurnText([]byte(test.raw))
			require.NoError(t, err)
			require.Equal(t, test.want, actual)
		})
	}
	for _, raw := range []string{
		`[{"role":"assistant","type":"text","text":"not a user"}]`,
		`[{"type":"function_call_output","output":"not a user","text":"not a user"}]`,
		`{"wrapper":{"role":"user","content":"not a top-level input"}}`,
		`[{"type":"text","text":42}]`,
		`[]`,
	} {
		_, err := expertUserTurnText([]byte(raw))
		requireTeamContextError(t, err, "team_expert_feedback_invalid")
	}
}
