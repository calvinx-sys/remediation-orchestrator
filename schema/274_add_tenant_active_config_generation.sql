-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Counts changes of tenants.active_config_id. Reactivating an earlier config
-- yields a new generation, so caches keyed by it notice an A -> B -> A switch
-- even when they never observed B.
alter table tenants add column active_config_generation bigint not null default 0;

-- Older service instances can still activate configs during a rolling upgrade.
CREATE FUNCTION advance_tenant_active_config_generation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.active_config_generation := OLD.active_config_generation + 1;
    RETURN NEW;
END;
$$;

CREATE TRIGGER advance_tenant_active_config_generation
    BEFORE UPDATE OF active_config_id ON tenants
    FOR EACH ROW WHEN (OLD.active_config_id IS DISTINCT FROM NEW.active_config_id)
    EXECUTE FUNCTION advance_tenant_active_config_generation();

---- create above / drop below ----

DROP TRIGGER advance_tenant_active_config_generation ON tenants;
DROP FUNCTION advance_tenant_active_config_generation();
alter table tenants drop column active_config_generation;
