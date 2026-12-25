package model

import "time"

// Kinds of messages. Each can be muted on its own.
const (
	NotifyMessage  = "message"  // a workflow's own "notify" step
	NotifyDevice   = "device"   // a disk is almost full
	NotifyService  = "service"  // a program that should run stays stopped
	NotifyWorkflow = "workflow" // an automatic run failed
	NotifyCI       = "ci"       // a CI job failed
	NotifySecurity = "security" // a new key or administrator, a changed protection
	NotifyServer   = "server"   // the server was off, a backup or update failed
)

// NotifyKinds lists every kind a user can mute.
var NotifyKinds = []string{NotifyMessage, NotifyDevice, NotifyService, NotifyWorkflow, NotifyCI, NotifySecurity, NotifyServer}

// Notification is one message Orbit sent.
type Notification struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Body      string    `json:"message"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
}

// NotificationPrefs is what one user wants to receive as push messages.
type NotificationPrefs struct {
	Muted     []string `json:"muted"`
	QuietFrom string   `json:"quiet_from"` // HH:MM in server time, empty for none
	QuietTo   string   `json:"quiet_to"`
}

// PushSubscription is one browser that receives messages. Its address and keys
// stay on the server: whoever knows them can send to it.
type PushSubscription struct {
	ID          string     `json:"id"`
	UserID      string     `json:"-"`
	Endpoint    string     `json:"-"`
	P256dh      string     `json:"-"`
	Auth        string     `json:"-"`
	Label       string     `json:"label"`
	CreatedAt   time.Time  `json:"created_at"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}
