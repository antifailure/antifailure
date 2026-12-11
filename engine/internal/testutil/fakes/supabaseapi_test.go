package fakes

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// recordingTB wraps a testing.TB to capture Errorf calls without failing.
type recordingTB struct {
	testing.TB
	errors []string
}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.errors = append(r.errors, formatArgs(format, args...))
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Cleanup(func()) {}

func formatArgs(format string, args ...any) string {
	return strings.ReplaceAll(format, "%s", "%v")
}

func do(t *testing.T, req *http.Request) *http.Response {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	return resp
}

func TestSupabaseAPI_CreateAndList(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
	})

	// Create first branch.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"af-cand-gv_1","git_branch":"from=gv_1,env=env_1","persistent":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create request failed: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}
	var created map[string]any
	json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	branchID := created["id"].(string)
	branchRef := created["project_ref"].(string)
	if branchID == "" || branchRef == "" {
		t.Fatalf("create response missing id or ref: %v", created)
	}

	// List branches.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var list []map[string]any
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()

	if len(list) != 2 {
		t.Fatalf("expected 2 rows (default + created), got %d", len(list))
	}
	// Default row first.
	if list[0]["id"] != "default-main-id" || list[0]["is_default"] != true {
		t.Fatalf("default row not first or not marked default: %v", list[0])
	}
	// Created row second.
	if list[1]["id"] != branchID || list[1]["name"] != "af-cand-gv_1" {
		t.Fatalf("created row not as expected: %v", list[1])
	}

	// Create second branch with same name should 409.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"af-cand-gv_1","persistent":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("second create request failed: %v", err)
	}
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409, got %d", resp.StatusCode)
	}
	var errBody map[string]string
	json.NewDecoder(resp.Body).Decode(&errBody)
	resp.Body.Close()
	if errBody["message"] != "Branch name already exists" {
		t.Fatalf("unexpected error message: %v", errBody)
	}
}

func TestSupabaseAPI_ListStatusSequence(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
		ListStatuses:  []string{"CREATING_PROJECT", "RUNNING_MIGRATIONS", "FUNCTIONS_DEPLOYED", "FUNCTIONS_DEPLOYED", "MIGRATIONS_FAILED"},
	})

	// Create a branch.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"test-branch","persistent":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	var created map[string]any
	json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	branchID := created["id"].(string)

	// First listing: CREATING_PROJECT
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list 1 failed: %v", err)
	}
	var list1 []map[string]any
	json.NewDecoder(resp.Body).Decode(&list1)
	resp.Body.Close()
	for _, row := range list1 {
		if row["id"] == branchID {
			if row["status"] != "CREATING_PROJECT" {
				t.Fatalf("first listing status: expected CREATING_PROJECT, got %v", row["status"])
			}
			break
		}
	}

	// Second listing: RUNNING_MIGRATIONS
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list 2 failed: %v", err)
	}
	var list2 []map[string]any
	json.NewDecoder(resp.Body).Decode(&list2)
	resp.Body.Close()
	for _, row := range list2 {
		if row["id"] == branchID {
			if row["status"] != "RUNNING_MIGRATIONS" {
				t.Fatalf("second listing status: expected RUNNING_MIGRATIONS, got %v", row["status"])
			}
			break
		}
	}

	// Third listing: FUNCTIONS_DEPLOYED
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list 3 failed: %v", err)
	}
	var list3 []map[string]any
	json.NewDecoder(resp.Body).Decode(&list3)
	resp.Body.Close()
	for _, row := range list3 {
		if row["id"] == branchID {
			if row["status"] != "FUNCTIONS_DEPLOYED" {
				t.Fatalf("third listing status: expected FUNCTIONS_DEPLOYED, got %v", row["status"])
			}
			break
		}
	}

	// Fourth listing: FUNCTIONS_DEPLOYED (repeats)
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list 4 failed: %v", err)
	}
	var list4 []map[string]any
	json.NewDecoder(resp.Body).Decode(&list4)
	resp.Body.Close()
	for _, row := range list4 {
		if row["id"] == branchID {
			if row["status"] != "FUNCTIONS_DEPLOYED" {
				t.Fatalf("fourth listing status: expected FUNCTIONS_DEPLOYED, got %v", row["status"])
			}
			break
		}
	}

	// Fifth listing: MIGRATIONS_FAILED (last value repeats)
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list 5 failed: %v", err)
	}
	var list5 []map[string]any
	json.NewDecoder(resp.Body).Decode(&list5)
	resp.Body.Close()
	for _, row := range list5 {
		if row["id"] == branchID {
			if row["status"] != "MIGRATIONS_FAILED" {
				t.Fatalf("fifth listing status: expected MIGRATIONS_FAILED, got %v", row["status"])
			}
			break
		}
	}

	// Sixth listing: still MIGRATIONS_FAILED
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list 6 failed: %v", err)
	}
	var list6 []map[string]any
	json.NewDecoder(resp.Body).Decode(&list6)
	resp.Body.Close()
	for _, row := range list6 {
		if row["id"] == branchID {
			if row["status"] != "MIGRATIONS_FAILED" {
				t.Fatalf("sixth listing status: expected MIGRATIONS_FAILED, got %v", row["status"])
			}
			break
		}
	}
}

func TestSupabaseAPI_DetailStatusSequence(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef:  "projref",
		DetailStatuses: []string{"COMING_UP", "ACTIVE_HEALTHY"},
	})

	// Create a branch.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"test-branch","persistent":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	var created map[string]any
	json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	branchID := created["id"].(string)

	// First detail: COMING_UP
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/branches/"+branchID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("detail 1 failed: %v", err)
	}
	var detail1 map[string]any
	json.NewDecoder(resp.Body).Decode(&detail1)
	resp.Body.Close()
	if detail1["status"] != "COMING_UP" {
		t.Fatalf("first detail status: expected COMING_UP, got %v", detail1["status"])
	}

	// Second detail: ACTIVE_HEALTHY
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/branches/"+branchID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("detail 2 failed: %v", err)
	}
	var detail2 map[string]any
	json.NewDecoder(resp.Body).Decode(&detail2)
	resp.Body.Close()
	if detail2["status"] != "ACTIVE_HEALTHY" {
		t.Fatalf("second detail status: expected ACTIVE_HEALTHY, got %v", detail2["status"])
	}

	// Third detail: ACTIVE_HEALTHY (repeats)
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/branches/"+branchID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("detail 3 failed: %v", err)
	}
	var detail3 map[string]any
	json.NewDecoder(resp.Body).Decode(&detail3)
	resp.Body.Close()
	if detail3["status"] != "ACTIVE_HEALTHY" {
		t.Fatalf("third detail status: expected ACTIVE_HEALTHY, got %v", detail3["status"])
	}
}

func TestSupabaseAPI_DeletePersistent(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
	})

	// Create a persistent branch.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"test-branch","persistent":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	var created map[string]any
	json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	branchID := created["id"].(string)

	// Delete persistent branch should 422.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodDelete, api.URL()+"/branches/"+branchID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", resp.StatusCode)
	}
	var errBody map[string]string
	json.NewDecoder(resp.Body).Decode(&errBody)
	resp.Body.Close()
	if !strings.Contains(strings.ToLower(errBody["message"]), "persistent") {
		t.Fatalf("expected persistent error, got %v", errBody)
	}

	// PATCH persistent false.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodPatch, api.URL()+"/branches/"+branchID, strings.NewReader(`{"persistent":false}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("patch failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Delete again should succeed.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodDelete, api.URL()+"/branches/"+branchID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("second delete failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var okBody map[string]string
	json.NewDecoder(resp.Body).Decode(&okBody)
	resp.Body.Close()
	if okBody["message"] != "ok" {
		t.Fatalf("expected ok message, got %v", okBody)
	}

	// Branch should be gone from listing.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list after delete failed: %v", err)
	}
	var list []map[string]any
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	for _, row := range list {
		if row["id"] == branchID {
			t.Fatalf("branch still in listing after delete")
		}
	}
}

func TestSupabaseAPI_DefaultBranchWrites(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef:   "projref",
		DefaultBranchID: "default-main-id",
	})

	// PATCH the default branch.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPatch, api.URL()+"/branches/default-main-id", strings.NewReader(`{"branch_name":"new-name"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("patch default failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// DELETE the default branch.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodDelete, api.URL()+"/branches/default-main-id", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete default failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Check DefaultBranchWrites recorded both.
	writes := api.DefaultBranchWrites()
	if len(writes) != 2 {
		t.Fatalf("expected 2 default branch writes, got %d: %v", len(writes), writes)
	}
	if writes[0].Method != "PATCH" || !strings.Contains(writes[0].Path, "default-main-id") {
		t.Fatalf("first write not PATCH to default: %v", writes[0])
	}
	if writes[1].Method != "DELETE" || !strings.Contains(writes[1].Path, "default-main-id") {
		t.Fatalf("second write not DELETE to default: %v", writes[1])
	}

	// Also check PATCH persistent on default branch is recorded.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodPatch, api.URL()+"/branches/default-main-id", strings.NewReader(`{"persistent":false}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("patch persistent default failed: %v", err)
	}
	resp.Body.Close()

	writes = api.DefaultBranchWrites()
	if len(writes) != 3 {
		t.Fatalf("expected 3 default branch writes, got %d", len(writes))
	}
}

func TestSupabaseAPI_UnexpectedPath(t *testing.T) {
	t.Parallel()

	// Use a recording TB to capture the error without failing the test.
	rec := &recordingTB{}
	api := NewSupabaseAPI(rec, SupabaseAPIOptions{
		ProductionRef: "projref",
	})

	// Make a request to an unknown path.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/unknown", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
	var errBody map[string]string
	json.NewDecoder(resp.Body).Decode(&errBody)
	resp.Body.Close()
	if errBody["message"] != "unexpected request" {
		t.Fatalf("unexpected error message: %v", errBody)
	}

	// The fake should have called t.Errorf.
	if len(rec.errors) == 0 {
		t.Fatalf("expected fake to call t.Errorf for unexpected request")
	}
	if !strings.Contains(rec.errors[0], "unexpected request") {
		t.Fatalf("error message not as expected: %v", rec.errors)
	}
}

func TestSupabaseAPI_DefaultBranchDetail(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef:   "projref",
		DefaultBranchID: "default-main-id",
	})

	// GET detail of default branch.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/branches/default-main-id", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("detail request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var detail map[string]any
	json.NewDecoder(resp.Body).Decode(&detail)
	resp.Body.Close()

	if detail["ref"] != "projref" {
		t.Fatalf("default branch detail ref: expected projref, got %v", detail["ref"])
	}
	if detail["db_host"] != "db.projref.supabase.co" {
		t.Fatalf("default branch detail db_host: expected db.projref.supabase.co, got %v", detail["db_host"])
	}

	// The default branch detail should NOT be recorded as a write.
	writes := api.DefaultBranchWrites()
	if len(writes) != 0 {
		t.Fatalf("default branch detail was recorded as a write: %v", writes)
	}
}

func TestSupabaseAPI_APIKeys(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
	})

	// Create a branch to get its ref.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"test-branch","persistent":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	var created map[string]any
	json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	branchRef := created["project_ref"].(string)

	// GET API keys for the branch's ref.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/"+branchRef+"/api-keys?reveal=true", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("apikeys request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var keys []map[string]string
	json.NewDecoder(resp.Body).Decode(&keys)
	resp.Body.Close()

	if len(keys) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(keys))
	}
	foundAnon := false
	foundService := false
	for _, k := range keys {
		if k["name"] == "anon" && k["type"] == "legacy" && strings.HasPrefix(k["api_key"], "fake-anon-") {
			foundAnon = true
		}
		if k["name"] == "service_role" && k["type"] == "legacy" && strings.HasPrefix(k["api_key"], "fake-service-") {
			foundService = true
		}
	}
	if !foundAnon {
		t.Fatalf("anon key not found or malformed: %v", keys)
	}
	if !foundService {
		t.Fatalf("service_role key not found or malformed: %v", keys)
	}
}

func TestSupabaseAPI_PoolerConfig(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
	})

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/config/database/pooler", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("pooler request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var poolers []any
	json.NewDecoder(resp.Body).Decode(&poolers)
	resp.Body.Close()

	if len(poolers) != 0 {
		t.Fatalf("expected empty pooler list, got %v", poolers)
	}
}

func TestSupabaseAPI_Rows(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
	})

	// Create two branches.
	for i := 1; i <= 2; i++ {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"branch-`+string(rune('0'+i))+`","persistent":true}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("create %d failed: %v", i, err)
		}
		resp.Body.Close()
	}

	rows := api.Rows()
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows (default + 2 created), got %d", len(rows))
	}
	if rows[0].ID != "default-main-id" || !rows[0].IsDefault {
		t.Fatalf("first row not default: %v", rows[0])
	}
	if rows[1].Name != "branch-1" || rows[1].IsDefault {
		t.Fatalf("second row not branch-1: %v", rows[1])
	}
	if rows[2].Name != "branch-2" || rows[2].IsDefault {
		t.Fatalf("third row not branch-2: %v", rows[2])
	}
}

func TestSupabaseAPI_RequestsRecording(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
	})

	// Make a few requests.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	do(t, req).Body.Close()

	req, _ = http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"test","persistent":true}`))
	req.Header.Set("Content-Type", "application/json")
	do(t, req).Body.Close()

	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/branches/br-1", nil)
	do(t, req).Body.Close()

	requests := api.Requests()
	if len(requests) != 3 {
		t.Fatalf("expected 3 requests recorded, got %d", len(requests))
	}
	if requests[0].Method != "GET" || requests[0].Path != "/projects/projref/branches" {
		t.Fatalf("first request not as expected: %v", requests[0])
	}
	if requests[1].Method != "POST" || requests[1].Path != "/projects/projref/branches" {
		t.Fatalf("second request not as expected: %v", requests[1])
	}
	if requests[2].Method != "GET" || !strings.HasPrefix(requests[2].Path, "/branches/") {
		t.Fatalf("third request not as expected: %v", requests[2])
	}
	// Check body is recorded for POST.
	if !strings.Contains(requests[1].Body, "branch_name") {
		t.Fatalf("POST body not recorded: %v", requests[1].Body)
	}
}

func TestSupabaseAPI_OnCreateCallback(t *testing.T) {
	t.Parallel()

	var createdName, createdID, createdRef string
	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
		OnCreate: func(name, id, ref string) {
			createdName = name
			createdID = id
			createdRef = ref
		},
	})

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, api.URL()+"/projects/projref/branches", strings.NewReader(`{"branch_name":"callback-test","persistent":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	resp.Body.Close()

	if createdName != "callback-test" {
		t.Fatalf("OnCreate name: expected callback-test, got %q", createdName)
	}
	if createdID == "" {
		t.Fatalf("OnCreate id: expected non-empty, got empty")
	}
	if createdRef == "" {
		t.Fatalf("OnCreate ref: expected non-empty, got empty")
	}
}

func TestSupabaseAPI_UnknownBranchDetail404(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
	})

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/branches/unknown-id", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
	var errBody map[string]string
	json.NewDecoder(resp.Body).Decode(&errBody)
	resp.Body.Close()
	if errBody["message"] != "Branch not found" {
		t.Fatalf("unexpected error message: %v", errBody)
	}
}

func TestSupabaseAPI_DefaultBranchName(t *testing.T) {
	t.Parallel()

	api := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef:     "projref",
		DefaultBranchName: "custom-main",
	})

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, api.URL()+"/projects/projref/branches", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var list []map[string]any
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()

	if len(list) != 1 {
		t.Fatalf("expected 1 row (default), got %d", len(list))
	}
	if list[0]["name"] != "custom-main" {
		t.Fatalf("default branch name: expected custom-main, got %v", list[0]["name"])
	}
	if list[0]["id"] != "default-main-id" || list[0]["is_default"] != true {
		t.Fatalf("default row not as expected: %v", list[0])
	}

	// Default when empty.
	api2 := NewSupabaseAPI(t, SupabaseAPIOptions{
		ProductionRef: "projref",
	})
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, api2.URL()+"/projects/projref/branches", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list request failed: %v", err)
	}
	var list2 []map[string]any
	json.NewDecoder(resp.Body).Decode(&list2)
	resp.Body.Close()
	if list2[0]["name"] != "main" {
		t.Fatalf("default branch name when empty: expected main, got %v", list2[0]["name"])
	}
}
