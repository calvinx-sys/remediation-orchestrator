---
sidebar_position: 3
description: Pause and resume breakfix workflows during maintenance.
---

# Pause Breakfix Workflows

Use the **Pause** button on the **Break/Fix** > **Maintenance** page to temporarily stop breakfix workflows from starting new runs during maintenance.

## Before you begin

You need permission to administer workflows. Only workflows configured to pause during maintenance are affected. You can review the affected workflows in the **Workflows** table on the Maintenance page.

Pausing does not stop runs that are already in progress. Workflows included when you selected **Pause** cannot be enabled individually until you resume. Resuming re-enables only the workflows the pause disabled: a workflow an operator disabled before or during the pause stays disabled.

Pausing and disabling stop launches from triggers and from the API. They do not stop runs that a `temporal.schedule()` entrypoint starts: Temporal starts those runs directly, without checking whether the workflow is disabled or paused.

## Pause workflows

1. Open **Break/Fix** > **Maintenance**.
2. Select **Pause**.
3. Review the workflows that will be paused.
4. Optionally select **Enable maintenance mode for running workflows** to also enable maintenance mode while workflows are paused. Maintenance mode blocks SSH commands on breakfix nodes for running workflows.
5. Select **Pause** to confirm.

The affected workflows stop launching new runs. When at least one workflow is paused for maintenance, the page updates to show a **Resume** button. In the **Workflows** table, the **Status** column shows **Paused for maintenance** for workflows that resuming re-enables, and **Disabled** for workflows that an operator disabled.

If the **Workflows** table is empty and **Enable maintenance mode for running workflows** is left unchecked, confirming **Pause** changes no state. The button remains **Pause**. Configure a workflow's **Pause on Maintenance** setting before pausing workflows.

## Resume workflows

1. Open **Break/Fix** > **Maintenance**.
2. Select **Resume**.
3. Review the workflows that will resume.
4. Select **Resume** to confirm.

If maintenance mode was enabled when workflows were paused, resuming workflows also disables maintenance mode.

## Configure which workflows are affected

To include or exclude a workflow from this operation, open **Workflow Management** and change its **Pause on Maintenance** setting. Changes apply the next time workflows are paused.

While workflows are paused, **Workflow Management** locks the **Pause on Maintenance** setting. To exclude a workflow from later pauses during that time, send `POST /workflows/{script_name}/{workflow_name}/pause_on_maintenance` with the form value `pause=false`, and name the tenant with the `X-Tenant-UUID` header. The workflow stays paused, and stays listed on the Maintenance page, until you resume.
