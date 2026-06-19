package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestRentalRequestApprovalDispatchReturnFlow(t *testing.T) {
	store, err := loadStore(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(withCORS(routes(store)))
	defer server.Close()

	var vehicles struct {
		Vehicles []Vehicle `json:"vehicles"`
	}
	doJSON(t, http.MethodGet, server.URL+"/api/vehicles", nil, &vehicles, http.StatusOK)
	if len(vehicles.Vehicles) == 0 {
		t.Fatal("expected seeded vehicles")
	}
	vehicle := vehicles.Vehicles[0]

	createPayload := createRequestPayload{
		Requester:   "ApiUser",
		Department:  "Ops",
		Phone:       "13800000000",
		Destination: "Depot",
		Purpose:     "Check",
		VehicleType: vehicle.Type,
		StartAt:     "2026-06-22T09:00",
		EndAt:       "2026-06-22T11:00",
	}
	var created RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests", createPayload, &created, http.StatusCreated)
	if created.Status != "pending" {
		t.Fatalf("created status = %s, want pending", created.Status)
	}

	var approved RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests/"+created.ID+"/approve", actionPayload{Actor: "Lead", Note: "ok"}, &approved, http.StatusOK)
	if approved.Status != "approved" {
		t.Fatalf("approved status = %s, want approved", approved.Status)
	}

	var dispatched RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests/"+created.ID+"/dispatch", actionPayload{Actor: "Dispatcher", VehicleID: vehicle.ID, Note: "ok"}, &dispatched, http.StatusOK)
	if dispatched.Status != "dispatched" || dispatched.VehicleID != vehicle.ID {
		t.Fatalf("dispatch result = %#v", dispatched)
	}

	var completed RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests/"+created.ID+"/return", actionPayload{Actor: "Dispatcher", Note: "done"}, &completed, http.StatusOK)
	if completed.Status != "completed" {
		t.Fatalf("completed status = %s, want completed", completed.Status)
	}

	var overview map[string]int
	doJSON(t, http.MethodGet, server.URL+"/api/overview", nil, &overview, http.StatusOK)
	if overview["completed"] != 1 || overview["availableCars"] != len(vehicles.Vehicles) {
		t.Fatalf("unexpected overview: %#v", overview)
	}
}

func TestRentalRequestResubmitFlow(t *testing.T) {
	store, err := loadStore(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(withCORS(routes(store)))
	defer server.Close()

	createPayload := createRequestPayload{
		Requester:   "TestUser",
		Department:  "TestDept",
		Phone:       "13800000000",
		Destination: "TestDest",
		Purpose:     "TestPurpose",
		VehicleType: "商务车",
		StartAt:     "2026-06-22T09:00",
		EndAt:       "2026-06-22T11:00",
	}
	var created RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests", createPayload, &created, http.StatusCreated)
	if created.SubmitCount != 1 {
		t.Fatalf("initial submitCount = %d, want 1", created.SubmitCount)
	}

	var rejected RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests/"+created.ID+"/reject", actionPayload{Actor: "审批人", Note: "信息不全"}, &rejected, http.StatusOK)
	if rejected.Status != "rejected" {
		t.Fatalf("rejected status = %s, want rejected", rejected.Status)
	}

	resubmitPayload := resubmitPayload{
		Requester:   "TestUser",
		Department:  "TestDept",
		Phone:       "13800000000",
		Destination: "NewDest",
		Purpose:     "Updated purpose",
		VehicleType: "商务车",
		StartAt:     "2026-06-23T09:00",
		EndAt:       "2026-06-23T11:00",
		Actor:       "申请人",
	}
	var resubmitted RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests/"+created.ID+"/resubmit", resubmitPayload, &resubmitted, http.StatusOK)
	if resubmitted.Status != "pending" {
		t.Fatalf("resubmitted status = %s, want pending", resubmitted.Status)
	}
	if resubmitted.SubmitCount != 2 {
		t.Fatalf("resubmitted submitCount = %d, want 2", resubmitted.SubmitCount)
	}
	if resubmitted.Destination != "NewDest" {
		t.Fatalf("resubmitted destination = %s, want NewDest", resubmitted.Destination)
	}
	if resubmitted.RejectReason != "" {
		t.Fatalf("resubmitted rejectReason should be empty, got %s", resubmitted.RejectReason)
	}

	logCount := 0
	abnormalLogCount := 0
	for _, log := range store.Logs {
		if log.RequestID == created.ID {
			logCount++
			if log.Action == "abnormal" {
				abnormalLogCount++
			}
		}
	}
	if logCount < 3 {
		t.Fatalf("expected at least 3 logs for request, got %d", logCount)
	}
	if abnormalLogCount != 0 {
		t.Fatalf("expected 0 abnormal logs before threshold, got %d", abnormalLogCount)
	}
}

func TestResubmitExceedsThreshold(t *testing.T) {
	store, err := loadStore(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(withCORS(routes(store)))
	defer server.Close()

	createPayload := createRequestPayload{
		Requester:   "TestUser",
		Department:  "TestDept",
		Phone:       "13800000000",
		Destination: "TestDest",
		Purpose:     "TestPurpose",
		VehicleType: "商务车",
		StartAt:     "2026-06-22T09:00",
		EndAt:       "2026-06-22T11:00",
	}
	var created RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests", createPayload, &created, http.StatusCreated)

	for i := 0; i < 3; i++ {
		doJSON(t, http.MethodPost, server.URL+"/api/requests/"+created.ID+"/reject", actionPayload{Actor: "审批人", Note: "再改改"}, nil, http.StatusOK)
		resubmitPayload := resubmitPayload{
			Requester:   "TestUser",
			Department:  "TestDept",
			Phone:       "13800000000",
			Destination: "Dest" + string(rune('0'+i)),
			Purpose:     "Purpose",
			VehicleType: "商务车",
			StartAt:     "2026-06-22T09:00",
			EndAt:       "2026-06-22T11:00",
			Actor:       "申请人",
		}
		doJSON(t, http.MethodPost, server.URL+"/api/requests/"+created.ID+"/resubmit", resubmitPayload, nil, http.StatusOK)
	}

	store.mu.Lock()
	reqIndex := store.findRequest(created.ID)
	req := store.Requests[reqIndex]
	store.mu.Unlock()
	if req.SubmitCount != 4 {
		t.Fatalf("submitCount = %d, want 4", req.SubmitCount)
	}

	abnormalLogCount := 0
	for _, log := range store.Logs {
		if log.RequestID == created.ID && log.Action == "abnormal" {
			abnormalLogCount++
		}
	}
	if abnormalLogCount < 1 {
		t.Fatalf("expected at least 1 abnormal log after exceeding threshold, got %d", abnormalLogCount)
	}
}

func TestResubmitNonRejectedRequest(t *testing.T) {
	store, err := loadStore(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(withCORS(routes(store)))
	defer server.Close()

	createPayload := createRequestPayload{
		Requester:   "TestUser",
		Department:  "TestDept",
		Phone:       "13800000000",
		Destination: "TestDest",
		Purpose:     "TestPurpose",
		VehicleType: "商务车",
		StartAt:     "2026-06-22T09:00",
		EndAt:       "2026-06-22T11:00",
	}
	var created RentalRequest
	doJSON(t, http.MethodPost, server.URL+"/api/requests", createPayload, &created, http.StatusCreated)

	resubmitPayload := resubmitPayload{
		Requester:   "TestUser",
		Department:  "TestDept",
		Phone:       "13800000000",
		Destination: "NewDest",
		Purpose:     "Updated",
		VehicleType: "商务车",
		StartAt:     "2026-06-22T09:00",
		EndAt:       "2026-06-22T11:00",
		Actor:       "申请人",
	}

	var errBody map[string]string
	doJSON(t, http.MethodPost, server.URL+"/api/requests/"+created.ID+"/resubmit", resubmitPayload, &errBody, http.StatusBadRequest)
	if errBody["error"] == "" {
		t.Fatal("expected error when resubmitting non-rejected request")
	}
}

func doJSON(t *testing.T, method, url string, payload any, target any, wantStatus int) {
	t.Helper()

	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			t.Fatal(err)
		}
	}

	req, err := http.NewRequest(method, url, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != wantStatus {
		var errBody map[string]string
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		t.Fatalf("%s %s status = %d, want %d, body = %#v", method, url, resp.StatusCode, wantStatus, errBody)
	}
	if target != nil {
		if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
			t.Fatal(err)
		}
	}
}
