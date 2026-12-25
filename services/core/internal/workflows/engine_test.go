package workflows

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/config"
	"github.com/vctr/compute-hub/services/core/internal/db"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

type fakeWol struct{ calls int }

func (f *fakeWol) Send(mac, _ string, _ int) (string, error) {
	f.calls++
	return mac, nil
}

func TestValidateStepsAndScheduleSafety(t *testing.T) {
	// Rejects unknown/shell step
	if err := ValidateSteps([]model.WorkflowStep{{Type: "shell", Message: "rm -rf /"}}); err == nil {
		t.Fatal("expected shell step rejected")
	}
	// Rejects empty steps
	if err := ValidateSteps(nil); err == nil {
		t.Fatal("expected empty steps rejected")
	}

	// Destructive step raises requiresConfirm and blocks scheduling
	destSteps := []model.WorkflowStep{
		{Type: "device_action", DeviceID: "dev_1", ActionType: "restart"},
	}
	if err := ValidateSteps(destSteps); err != nil {
		t.Fatalf("unexpected validation err: %v", err)
	}
	reqConfirm, minRole := AssessRisk(destSteps)
	if !reqConfirm || minRole != model.RoleAdmin {
		t.Fatalf("expected confirm=true minRole=admin, got confirm=%v role=%s", reqConfirm, minRole)
	}
	iv := 30
	if err := ValidateSchedule("interval", &iv, reqConfirm); err == nil {
		t.Fatal("expected destructive scheduled workflow to be rejected")
	}

	// Non-destructive step allows scheduling
	safeSteps := []model.WorkflowStep{
		{Type: "device_action", DeviceID: "dev_1", ActionType: "refresh_metrics"},
		{Type: "notify", Message: "Refreshed"},
	}
	reqConfirm, minRole = AssessRisk(safeSteps)
	if reqConfirm || minRole != model.RoleOperator {
		t.Fatalf("expected confirm=false role=operator, got confirm=%v role=%s", reqConfirm, minRole)
	}
	if err := ValidateSchedule("interval", &iv, reqConfirm); err != nil {
		t.Fatalf("expected safe schedule allowed, got %v", err)
	}
}

func TestRunnerExecuteAndCancel(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sqlDB, err := db.Open(context.Background(), ":memory:", logger)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	st := store.New(sqlDB)
	h := hub.New(logger)
	aud := audit.NewRecorder(st, logger, nil)
	fw := &fakeWol{}
	runner := NewRunner(config.Config{WolBroadcast: "255.255.255.255", WolPort: 9}, st, h, aud, fw, logger)
	var messages []notify.Message
	runner.Notify = func(_ context.Context, m notify.Message) error {
		messages = append(messages, m)
		return nil
	}

	dev, err := st.CreateDevice(context.Background(), store.CreateDeviceInput{
		Name:       "MacBook Pro M4 Pro",
		OS:         "darwin",
		MACAddress: "AA:BB:CC:DD:EE:FF",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Run a simple wake + notify workflow
	wf, err := st.CreateWorkflow(context.Background(), store.CreateWorkflowInput{
		Name:    "Wake & Notify",
		Enabled: true,
		Steps: []model.WorkflowStep{
			{Type: "wake_device", DeviceID: dev.ID},
			{Type: "notify", Message: "Wake packet sent"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	job, err := runner.EnqueueWorkflow(context.Background(), wf, "manual", nil, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := st.GetJob(context.Background(), job.ID)
		if cur.Status == "succeeded" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	final, _ := st.GetJob(context.Background(), job.ID)
	if final.Status != "succeeded" || fw.calls != 1 {
		t.Fatalf("expected succeeded job with 1 wol call, got status=%s calls=%d err=%s", final.Status, fw.calls, final.ErrorMessage)
	}
	if len(messages) != 1 || messages[0].Title != "Wake & Notify" || messages[0].Body != "Wake packet sent" || messages[0].Kind != model.NotifyMessage {
		t.Fatalf("messages: %+v", messages)
	}
	logs, _ := st.ListJobLogs(context.Background(), job.ID, 50)
	if len(logs) < 3 {
		t.Fatalf("expected >=3 job logs, got %d", len(logs))
	}

	// 2. Run a long delay workflow and cancel it immediately
	wfDelay, err := st.CreateWorkflow(context.Background(), store.CreateWorkflowInput{
		Name:    "Cancellable Delay",
		Enabled: true,
		Steps: []model.WorkflowStep{
			{Type: "delay", DelaySeconds: 60},
			{Type: "notify", Message: "Should not run"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cJob, err := runner.EnqueueWorkflow(context.Background(), wfDelay, "manual", nil, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	cancelled, err := runner.Cancel(context.Background(), cJob.ID, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != "cancelled" {
		t.Fatalf("expected cancelled, got %s", cancelled.Status)
	}

	// 3. Only a failed run that nobody started by hand is worth a message.
	runner.reportFailure(model.Job{WorkflowID: &wf.ID, WorkflowName: wf.Name, TriggeredBy: "manual"})
	runner.reportFailure(model.Job{WorkflowName: "Made by Orbit", TriggeredBy: "schedule"})
	runner.reportFailure(model.Job{WorkflowID: &wf.ID, WorkflowName: wf.Name, TriggeredBy: "schedule", ErrorMessage: "no answer"})
	if len(messages) != 2 || messages[1].Title != "Wake & Notify failed" || messages[1].Body != "no answer" {
		t.Fatalf("messages: %+v", messages)
	}
}
