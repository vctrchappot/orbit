package store

import (
	"context"
	"time"
)

// WorkloadLoad is what all containers of a workload use together. CPU is 100 for
// one processor core, traffic is in bytes a second.
type WorkloadLoad struct {
	CPU, Memory, Network float64
}

// WorkloadPoint is one bucket of the history.
type WorkloadPoint struct {
	Start     time.Time `json:"t"`
	CPUAvg    float64   `json:"cpu_avg"`
	CPUMax    float64   `json:"cpu_max"`
	MemoryAvg float64   `json:"memory_avg"`
	MemoryMax float64   `json:"memory_max"`
	Network   float64   `json:"network_avg"`
}

// RecordWorkloadLoad adds a sample. It ignores a workload that is not on this device.
func (s *Store) RecordWorkloadLoad(ctx context.Context, deviceID, id string, at time.Time, l WorkloadLoad) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO workload_minutes (workload_id, minute, samples, cpu_sum, cpu_max, memory_sum, memory_max, network_sum)
		SELECT id, ?, 1, ?, ?, ?, ?, ? FROM workloads WHERE id = ? AND device_id = ?
		ON CONFLICT(workload_id, minute) DO UPDATE SET samples = samples + 1,
			cpu_sum = cpu_sum + excluded.cpu_sum, cpu_max = MAX(cpu_max, excluded.cpu_max),
			memory_sum = memory_sum + excluded.memory_sum, memory_max = MAX(memory_max, excluded.memory_max),
			network_sum = network_sum + excluded.network_sum
	`, at.Unix()/60, l.CPU, l.CPU, l.Memory, l.Memory, l.Network, id, deviceID)
	return err
}

// WorkloadHistory sums the minutes up into buckets. Time without samples is missing.
func (s *Store) WorkloadHistory(ctx context.Context, id string, since time.Time, bucket time.Duration) ([]WorkloadPoint, error) {
	width := max(int64(bucket/time.Minute), 1)
	rows, err := s.db.QueryContext(ctx, `
		SELECT minute / ? * ?, SUM(cpu_sum) / SUM(samples), MAX(cpu_max), SUM(memory_sum) / SUM(samples), MAX(memory_max),
			SUM(network_sum) / SUM(samples)
		FROM workload_minutes WHERE workload_id = ? AND minute >= ? GROUP BY 1 ORDER BY 1
	`, width, width, id, since.Unix()/60)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkloadPoint{}
	for rows.Next() {
		var p WorkloadPoint
		var minute int64
		if err := rows.Scan(&minute, &p.CPUAvg, &p.CPUMax, &p.MemoryAvg, &p.MemoryMax, &p.Network); err != nil {
			return nil, err
		}
		p.Start = time.Unix(minute*60, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// PruneWorkloadLoads deletes samples from before cutoff.
func (s *Store) PruneWorkloadLoads(ctx context.Context, cutoff time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM workload_minutes WHERE minute < ?`, cutoff.Unix()/60)
	return err
}
