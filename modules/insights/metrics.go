// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package insights

const (
	// Breakfix Effectiveness
	MetricBreakFixSuccessDuration              = "maestro_breakfix_automation_duration_seconds"
	MetricBreakFixOperatorDuration             = "maestro_breakfix_operator_duration_seconds"
	MetricBreakFixEngineerDuration             = "maestro_breakfix_engineer_duration_seconds"
	MetricBreakFixProviderDuration             = "maestro_breakfix_provider_duration_seconds"
	MetricBreakFixAutomationAssignmentDuration = "maestro_breakfix_automation_assignment_duration_seconds"
	MetricBreakFixDrainToTriageDuration        = "maestro_breakfix_drain_to_triage_duration_seconds"

	// Host Determination
	MetricDeterminationHosts           = "maestro_determination_hosts"
	MetricDeterminationOfflineDuration = "maestro_determination_offline_duration_seconds"
	MetricRecidivousHostFailures       = "maestro_recidivious_host_failures"
	MetricRecidivousHosts              = "maestro_recidivous_hosts"
	MetricIrregularHosts               = "maestro_irregular_hosts"
	MetricBreakFixValidationStatus     = "maestro_breakfix_validation_status_count"

	// Slurm
	MetricSlurmReservationHosts         = "maestro_slurm_reservation_hosts"
	MetricSlurmPartitionHosts           = "maestro_slurm_partition_hosts"
	MetricSlurmStateHosts               = "maestro_slurm_state_hosts"
	MetricSlurmStateFlagHosts           = "maestro_slurm_state_flag_hosts"
	MetricSlurmHosts                    = "maestro_slurm_hosts"
	MetricSlurmMultipleReservationHosts = "maestro_slurm_multiple_reservation_hosts"

	// Node Routed
	MetricNodeRoutedRecords         = "maestro_node_routed"
	MetricNodeRoutedCorrectly       = "maestro_node_routed_correctly"
	MetricNodesRoutedTotal          = "maestro_nodes_routed_total"
	MetricNodesRoutedCorrectlyTotal = "maestro_nodes_routed_correctly_total"

	// NVL Domains
	MetricNVLDomains = "maestro_available_nvl_domains"
)

func (mod *Module) defineMetrics() {
	if mod.metricsModule == nil {
		// Some tests do not instantiate the metrics module
		return
	}

	// Common bucket boundaries for time-based histogram metrics (in seconds)
	timeHistogramBuckets := []float64{
		0,                 // 0 seconds
		60,                // 1 minute
		60 * 5,            // 5 minutes
		60 * 15,           // 15 minutes
		60 * 30,           // 30 minutes
		60 * 60,           // 1 hour
		60 * 60 * 2,       // 2 hours
		60 * 60 * 4,       // 4 hours
		60 * 60 * 8,       // 8 hours
		60 * 60 * 12,      // 12 hours
		60 * 60 * 24,      // 1 day
		60 * 60 * 24 * 2,  // 2 days
		60 * 60 * 24 * 5,  // 5 days
		60 * 60 * 24 * 7,  // 7 days
		60 * 60 * 24 * 14, // 14 days
		60 * 60 * 24 * 30, // 30 days
	}
	// bucket boundaries for time-based histogram metrics (in seconds) for a shorter time period
	shortTimeHistogramBuckets := []float64{
		0,           // 0 seconds
		60,          // 1 minute
		60 * 5,      // 5 minutes
		60 * 10,     // 10 minutes
		60 * 15,     // 15 minutes
		60 * 20,     // 20 minutes
		60 * 25,     // 25 minutes
		60 * 30,     // 30 minutes
		60 * 35,     // 35 minutes
		60 * 40,     // 40 minutes
		60 * 45,     // 45 minutes
		60 * 50,     // 50 minutes
		60 * 55,     // 55 minutes
		60 * 60,     // 60 minutes
		60 * 70,     // 70 minutes
		60 * 80,     // 80 minutes
		60 * 90,     // 90 minutes
		60 * 100,    // 100 minutes
		60 * 110,    // 110 minutes
		60 * 60 * 2, // 2 hours
		60 * 60 * 3, // 3 hours
		60 * 60 * 4, // 4 hours
	}

	mod.metricsModule.DefineFloatHistogram(MetricBreakFixSuccessDuration, "Bucketed duration of breakfix runs", timeHistogramBuckets)
	mod.metricsModule.DefineFloatHistogram(MetricBreakFixOperatorDuration, "Time spent with operator during breakfix runs (seconds)", timeHistogramBuckets)
	mod.metricsModule.DefineFloatHistogram(MetricBreakFixEngineerDuration, "Time spent with engineer during breakfix runs (seconds)", timeHistogramBuckets)
	mod.metricsModule.DefineFloatHistogram(MetricBreakFixProviderDuration, "Time spent with provider during breakfix runs (seconds)", timeHistogramBuckets)
	mod.metricsModule.DefineFloatHistogram(MetricBreakFixAutomationAssignmentDuration, "Time spent with automation during breakfix runs (seconds)", timeHistogramBuckets)
	mod.metricsModule.DefineFloatHistogram(MetricBreakFixDrainToTriageDuration, "Time spent from the node being drained to entering breakfix (seconds)", shortTimeHistogramBuckets)

	mod.metricsModule.DefineIntGauge(MetricDeterminationHosts, "Number of hosts in each determination and subdetermination")
	mod.metricsModule.DefineIntGauge(MetricDeterminationOfflineDuration, "Duration of time hosts have spent offline in each determination and subdetermination")
	mod.metricsModule.DefineIntGauge(MetricRecidivousHostFailures, "Number of repeat failures per recidivious host")
	mod.metricsModule.DefineIntGauge(MetricRecidivousHosts, "Number of hosts currently meeting recidivism thresholds")
	mod.metricsModule.DefineIntGauge(MetricIrregularHosts, "Number of hosts in each irregularity")

	mod.metricsModule.DefineIntGauge(MetricSlurmReservationHosts, "Number of hosts in each Slurm reservation")
	mod.metricsModule.DefineIntGauge(MetricSlurmPartitionHosts, "Number of hosts in each Slurm partition")
	mod.metricsModule.DefineIntGauge(MetricSlurmStateHosts, "Number of hosts in each Slurm state")
	mod.metricsModule.DefineIntGauge(MetricSlurmStateFlagHosts, "Number of hosts with each Slurm state flag")
	mod.metricsModule.DefineIntGauge(MetricSlurmHosts, "Number of hosts in Slurm")
	mod.metricsModule.DefineIntGauge(MetricSlurmMultipleReservationHosts, "Number of hosts with more than one Slurm reservation")

	mod.metricsModule.DefineIntCounter(MetricBreakFixValidationStatus, "Counter for each validation status")

	mod.metricsModule.DefineIntGauge(MetricNodeRoutedRecords, "Node routed records")
	mod.metricsModule.DefineIntGauge(MetricNodeRoutedCorrectly, "Node routed correctly")
	mod.metricsModule.DefineIntCounter(MetricNodesRoutedTotal, "Total number of node routed events")
	mod.metricsModule.DefineIntCounter(MetricNodesRoutedCorrectlyTotal, "Total number of node routed correctly events")

	mod.metricsModule.DefineIntGauge(MetricNVLDomains, "Number of available NVL domains per domain size")
}
