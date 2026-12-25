package hub

import "strings"

// Each device has a second place in the hub for its workload account. The
// slash cannot be part of a device id, so nothing addressed to the management
// agent can ever reach the workload agent, nor the other way around.
const workloadSuffix = "/workloads"

// WorkloadSlot is where the workload agent of a device is connected.
func WorkloadSlot(deviceID string) string { return deviceID + workloadSuffix }

func isWorkloadSlot(key string) bool { return strings.HasSuffix(key, workloadSuffix) }
