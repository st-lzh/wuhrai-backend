package http

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
)

func runCustomToolTest(t *testing.T, actor string, body map[string]interface{}) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/tools/test", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	rec := httptest.NewRecorder()
	(&Server{}).HandleTestCustomTool(rec, req)

	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v, body=%s", err, rec.Body.String())
	}
	return rec, response
}

func TestCustomToolTestRequiresActor(t *testing.T) {
	rec, response := runCustomToolTest(t, "", map[string]interface{}{
		"name": "printf-test", "command": "/usr/bin/printf",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%v", rec.Code, response)
	}
}

func TestCustomToolTestExecutesRealCommand(t *testing.T) {
	printfPath, err := exec.LookPath("printf")
	if err != nil {
		t.Skip("printf not available")
	}
	rec, response := runCustomToolTest(t, "admin@example.com", map[string]interface{}{
		"id":      "printf-test",
		"name":    "printf-test",
		"command": printfPath,
		"args":    []string{"custom-tool-ok"},
		"timeout": 5000,
	})
	if rec.Code != http.StatusOK || response["success"] != true {
		t.Fatalf("status=%d body=%v", rec.Code, response)
	}
	data, ok := response["data"].(map[string]interface{})
	if !ok || data["stdout"] != "custom-tool-ok" || data["exitCode"] != float64(0) {
		t.Fatalf("unexpected result: %#v", response)
	}
}

func TestCustomToolTestReturnsRealExitCode(t *testing.T) {
	rec, response := runCustomToolTest(t, "admin@example.com", map[string]interface{}{
		"id":      "failing-test",
		"name":    "failing-test",
		"command": "/bin/sh",
		"args":    []string{"-c", "printf failure >&2; exit 7"},
		"timeout": 5000,
	})
	if rec.Code != http.StatusUnprocessableEntity || response["success"] != false {
		t.Fatalf("status=%d body=%v", rec.Code, response)
	}
	data := response["data"].(map[string]interface{})
	if data["exitCode"] != float64(7) || data["stderr"] != "failure" {
		t.Fatalf("unexpected result: %#v", response)
	}
}
