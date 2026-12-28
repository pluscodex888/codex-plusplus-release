package service

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamRoleReportTextPresentation(t *testing.T) {
	const report = `{"task_id":"task-one","summary":"黄鹂😀","evidence":[]}`
	for name, text := range map[string]string{
		"plain":            report,
		"whitespace":       "\r\n \t" + report + "\r\n",
		"fenced":           "```json\n" + report + "\n```",
		"bare fence":       "```\n" + report + "\n```",
		"crlf explanation": "Read completed.\r\n\r\n```json \t\r\n" + report + "\r\n```\r\nHanding off.",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := extractTeamRoleReportJSON(text)
			require.NoError(t, err)
			require.Equal(t, report, string(got), "the report itself must not be reserialized")
		})
	}
	for name, text := range map[string]string{
		"array":                        `[]`,
		"null":                         `null`,
		"two objects":                  report + report,
		"duplicate keys":               `{"a":1,"a":2}`,
		"nested duplicate keys":        "```json\n{\"x\":{\"a\":1,\"a\":2}}\n```",
		"missing closing fence":        "```json\n" + report,
		"two fenced objects":           "```json\n" + report + "\n```\n```json\n" + report + "\n```",
		"extra object outside":         "{}\n```json\n" + report + "\n```",
		"extra array outside":          "```json\n" + report + "\n```\n[]",
		"inline backtick outside":      "See `result`:\n```json\n" + report + "\n```",
		"language mismatch":            "```javascript\n" + report + "\n```",
		"fenced array":                 "```json\n[]\n```",
		"truncated object":             "```json\n{\"a\":\n```",
		"explanation over byte budget": strings.Repeat("黄", 1366) + "\n```json\n" + report + "\n```",
		"text over byte budget":        strings.Repeat(" ", teamRoleReportTextByteBudget) + report,
		"invalid utf8":                 string([]byte{'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'}),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := extractTeamRoleReportJSON(text)
			require.Error(t, err)
		})
	}
}

func TestTeamRoleReportTextOriginalCompletedStep(t *testing.T) {
	// Exact final assistant text from the failed live-r8. No fields or evidence
	// are repaired here; full handoff acceptance remains a separate gate.
	text, err := os.ReadFile("testdata/team-role-report-r8.txt")
	require.NoError(t, err)
	report, err := extractTeamRoleReportJSON(string(text))
	require.NoError(t, err)
	var object map[string]any
	require.NoError(t, common.Unmarshal(report, &object))
	require.Equal(t, "a229409bb3683df19f5dc065324b8fe1", object["task_id"])
	require.Equal(t, "main_program", object["role_key"])
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{
		map[string]any{"type": "reasoning", "content": []any{map[string]any{"type": "reasoning_text", "text": "not the report"}}},
		map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}},
	}})
	require.NoError(t, err)
	digest, err := TeamJSONDigest(response)
	require.NoError(t, err)
	step := model.TeamModelStep{State: "completed", ResponseJSON: model.TeamDocument(response), ResponseDigest: digest}
	require.True(t, teamStepContainsJSON(step, report))
	require.Equal(t, string(response), string(step.ResponseJSON), "original response retained")
	require.False(t, teamStepContainsJSON(step, []byte(strings.Replace(string(report), "a229409bb3683df19f5dc065324b8fe1", "different-task", 1))))
	step.State = "unknown"
	require.False(t, teamStepContainsJSON(step, report))
	step.State = "completed"
	step.ResponseDigest = strings.Repeat("0", 64)
	require.False(t, teamStepContainsJSON(step, report))
	step.ResponseJSON = model.TeamDocument(strings.Replace(string(response), `"status":"completed"`, `"status":"incomplete"`, 1))
	step.ResponseDigest, err = TeamJSONDigest([]byte(step.ResponseJSON))
	require.NoError(t, err)
	require.False(t, teamStepContainsJSON(step, report))
}
