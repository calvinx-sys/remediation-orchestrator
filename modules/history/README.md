# Node History

The Node History module allows Starlark scripts to record events happening on each node.
We'll be using this module to record when a node transitions between owners (DCA, SRE, CSP, user) and/or ticket states.

From within the script:

```
history.record_v2(cluster_id, hostname, history.ENTERED_BREAKFIX, tags = {"reason": "gpu_temp"})
```

The cluster_id argument identifies the cluster the node belongs to.

The hostname argument is required. For example, "gpu-h100-001-022-033".

The history event type is also required. Use one of the constants.
  - ENTERED_BREAKFIX
  - DIAGNOSED
  - ASSIGNED_TO_ENGINEER
  - ASSIGNED_TO_OPERATOR
  - ASSIGNED_TO_PROVIDER
  - AUTOMATED_REMEDIATION
  - VALIDATION
  - REPAIR
  - QUARANTINE
  - EXITED_BREAKFIX
  - SEEN
  - UNSEEN
  - GPURTM_FAILURE_PREDICTED
  - ROUTED_TO_POOR_PERFORMERS
  - SLOW_NODES_TESTING
  - SLOW_NODES_RELEASED
  - SLOW_NODES_TEST_FAILED
  - SLOW_NODES_TEST_DISCARDED
  - SLOW_NODES_REVIEW_PENDING

An optional argument "occurred_at" can be provided to set the event time.
Use either the RFC3339 "2006-01-02T15:04:05Z07:00" or the RFC3339Nano "2006-01-02T15:04:05.000Z07:00" patterns.

Each event type expects certain tags as outlined below.
Tags only support a string value. Passing any non-string value will fail.

## Read the current breakfix record

`history.current_breakfix_events(hostname)` returns a list of `NodeHistory` values
from the current open breakfix record in the workflow's tenant. It requires a
Temporal workflow context. Database errors propagate to the workflow.

The current record is the record with the greatest `breakfix_id` among the
hostname's `ENTERED_BREAKFIX` events. If that record has an `EXITED_BREAKFIX` event,
the result is an empty list. The function does not return an older open record.
A hostname with no entry event also returns an empty list. After a new entry event,
the function returns only the new record.

The list contains every event in that record, including its entry event. There is
no event filter, tag filter, result limit, or removal of duplicate events.
Events are ordered by `occurred_at` ascending, then `id` ascending for equal times.
The first database read selects the record ID. The second read uses
`EventsByBreakfixIDs`, the same event reader as the monitor overview timelines.
If the second read includes an exit event, the result is an empty list. A new entry
after the first read is visible on the next call. The two reads do not share a
database snapshot.

Node History identifies a node by tenant and hostname. A Machine ID in event tags
does not change that identity. If two Machines share a hostname within one record,
both sets of events remain in the result. Callers must inspect the Machine ID tags
before they use repair receipts. Records from earlier entries are excluded,
even when the hostname is reused by a different Machine.

Each value exposes the existing `NodeHistory` attributes, including `id`,
`occurred_at`, `event_type`, `tags`, `breakfix_id`, `workflow_id`, and `run_id`.

```python
events = history.current_breakfix_events(hostname = "node-001")
repairs = [event for event in events if event.event_type == history.REPAIR]
starts = [event for event in repairs if event.tags.get("status") == "START"]
```

## ENTERED_BREAKFIX

The node was was picked up by breakfix.
In a Slurm cluster, the trigger was the draining of the node with a reason code.
The node is not yet known for sure to be broken/unhealthy. Automated diagnosis commences.

Tags:
```
  {
    // Expected
    "reason": "gpu_temp",

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

The "reason" is the class of unavailability.
In a Slurm cluster, it is derived from the Slurm drain reason.

## DIAGNOSED

Breakfix completed the triage process and diagnosed the node as broken/unhealthy.

Tags:
```
  {
    // Expected
    "component": "GPU",

    // Optional
    "serial": "S000000X0000000",
    "signature": "..."
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

"Component" indicates what is broken:
- Cold Swap
- CPU
- Device Overheat
- Fan
- Full System
- GPU
- HDD/SSD
- Memory
- NIC
- Other/Unknown
- PSU
- System Board

The signature is a unique ID that represents the problem detected.

## ASSIGNED_TO_OPERATOR

The diagnosed problem required intervention by an SRE (mission control) and a ticket was created.

Tags:
```
  {
    // Expected
    "reason": "Replace hardware",
    "ticket": "TICKET-12345",
    "status": "OPEN",
    "resolved": "false",

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

"Ticket" is the relevant JIRA ticket number that was filed, or an equivalent consistent identifier of the case.

The ticket "status" is the current known status of the ticket or the case.

A ticket is "resolved" if its status indicates it was closed. Note: the value of this tag is a string, not a boolean.

## ASSIGNED_TO_ENGINEER

An unexpected error or situation occurred that was not properly handled by the breakfix workflow.
A ticket was filed for a DCA engineer to take a closer look.

Tags:
```
  {
    // Expected
    "reason": "Nil reference",
    "ticket": "TICKET-12345",
    "status": "OPEN",
    "resolved": "false",

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

## ASSIGNED_TO_PROVIDER

The node was returned to the cloud provider for remediation.

Tags:
```
  {
    // Expected
    "reason": "Faulty motherboard",
    "ticket": "AZURE-12345",
    "status": "OPEN",
    "resolved": "false",

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

## AUTOMATED_REMEDIATION

Breakfix is attempting to remediate the issue automatically. This is not currently implemented.

Tags:
```
  {
    // Expected
    "reason": "Firmware upgrade",

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

## VALIDATION

The node was returned after remediation (by SRE, DCA, CSP or automation). Validation has started. Generates 2 history events with tags to distinguish START then PASS|FAIL. These are used to determine the success rate after provider handoff

Tags:
```
  {
    // Expected
    "status": "START",
    "validation_type": "Single_Node_Screen_Test",

    // on failure
    "status": "FAIL", or the runbook status

    // on success
    "status": "PASS"

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
    "runbook": "whatever_runbook_used"
  }
```

## REPAIR

The node is in the repair/verification stage after remediation.
This event is treated identically to `VALIDATION` in downstream insights and determination logic.

Tags:
```
  {
    // No required tags

    // Optional
    "status": "START|PASS|FAIL",
    "validation_type": "Single_Node_Screen_Test",
    "message": "optional failure summary",
    "runbook": "optional runbook reference",
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

## QUARANTINE

The node has been quarantined, meaning it is being held in breakfix pending a bulk action by a DCA engineer.
The node could be isolated for batch processing, coordinated remediation efforts, or waiting on the provider to decide to accept nodes in a given failure.
This state is different from `ASSIGNED_TO_ENGINEER` which means someone will look into a specific failure.
Ultimately, DCA engineers are still responsible for ensuring that nodes move out of quarantine.

Tags:
```
  {
    // Expected
    "reason": "batch_gpu_replacement",

    // Optional
    "ticket": "TICKET-12345",
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

`reason` describes why the node is being quarantined.
`ticket` is the relevant JIRA ticket number or equivalent identifier tracking the bulk action.


## EXITED_BREAKFIX

The node was validated as healthy and returned to production. It is no longer owned by breakfix.

Tags:
```
  {
    // Expected

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

## SEEN

The node has been seen by Slurm and is known to exist.

Tags:
```
  {
    // Expected

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

## UNSEEN

The node that's previously been seen is not currently seen by Slurm. This may indicate it is decommissioned.

Tags:
```
  {
    // Expected

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

## GPURTM_FAILURE_PREDICTED

GPURTM predicted that the node is about to fail and called for it to be drained.

Tags:
```
  {
    // Expected

    // Optional
    "serial": "S000000X0000000",
    "model": "H100",
    "cluster": "example-dc-cs-001"
  }
```

The remaining event types belong to the workload canary and the slow-node pipeline.
A node they act on is reserved rather than drained, so it carries no drain reason.
These records are the only place the decision survives.
The tag keys are defined in `workflow_scripts/_shared/shared_canary_handoff.star`.

## ROUTED_TO_POOR_PERFORMERS

The workload canary measured the node as slow and moved it, undrained, into the poor-performers
reservation for the slow-node pipeline to pick up.

Tags:
```
  {
    // Expected
    "reason": "nemotron 621.4 TFLOPS below target 750.0",
    "failure_class": "throughput"
  }
```

## SLOW_NODES_TESTING

The slow-node pipeline took the node out of the poor-performers reservation and moved it into the
screen-test reservation. A TESTING record with no SLOW_NODES_RELEASED after it means a run moved the
node and never finished, which is what a later run cleans up.

Tags:
```
  {
    // Expected
    "home_reservation": "oos_triage_poor_performers",
    "test_reservation": "oos_val_screentest_reservation"
  }
```

## SLOW_NODES_RELEASED

The slow-node pipeline handed the node back out of the screen-test reservation. Closes the window
opened by SLOW_NODES_TESTING.

Tags:
```
  {
    // Expected
    "home_reservation": "oos_triage_poor_performers"
  }
```

## SLOW_NODES_TEST_FAILED

The node failed a screen test and the slow-node pipeline drained it for breakfix. The drain reason is
capped for human reading; these tags carry the untrimmed version.

Tags:
```
  {
    // Expected
    "screentest_script": "screen_test_v2.star",
    "screentest_workflow": "snst_pipeline",
    "screentest_run_id": "01a06490-d864-741d-b9c0-83640d1fff89",
    "drain_reason": "[SLOWNODE] snst failed: ...",
    "failure_detail": "the screen test's own failure message, in full",

    // Optional, present when the canary measured a throughput number
    "canary_tflops": "621.4",
    "canary_target": "750.0"
  }
```

## SLOW_NODES_TEST_DISCARDED

A screen test reported FAILED but never actually ran, so the result was thrown away instead of being
used to drain the node. Without this record a node retried every few hours leaves no trace.

Tags:
```
  {
    // Expected
    "screentest_script": "screen_test_v2.star",
    "screentest_workflow": "snst_pipeline",
    "screentest_run_id": "01a06490-d864-741d-b9c0-83640d1fff89",
    "discard_signature": "the matched never-ran pattern",
    "failure_detail": "the screen test's own failure message, in full"
  }
```

## SLOW_NODES_REVIEW_PENDING

The node passed every screen-test phase after the canary had flagged it, so it is parked for a human
to look at. Not a clean bill of health: the two disagreed. The record also stops the next run from
testing the node again while it waits.

Tags:
```
  {
    // Expected
    "snst_status": "PASSED",
    "multinode_status": "PASSED"
  }
```
