export type Role = 'admin' | 'tenant'
export interface Session {
  username: string
  csrf: string
  role: Role
}
export interface User {
  tenant_control?: boolean
  username: string
  enabled: boolean
  role: Role
  id: string
}
export interface Named {
  id: string
  name: string
}
export interface CardRental {
  state: string
  ready: boolean
  reserved: boolean
  tenant?: string
  ends_at?: string
  reminder_days: 0 | 1 | 3
  expired: boolean
}
export interface Device extends Named {
  rental?: CardRental
  host_id: string
  host_name: string
  vm_index: string
  host_online: boolean
  discovery_ok: boolean
  state: string
  instance_seen: number | null
  host_seen: number | null
  frame_at: number | null
  capture_state: string
  power_control?: boolean
  input_control?: boolean
  shortcuts?: boolean
  clipboard?: boolean
  power_status?: string
  power_action?: string
  power_detail?: string
}
export interface Listing {
  items: Device[]
  total: number
  hosts: Named[]
}
export interface Rental {
  id: string
  instance_id: string
  instance_name: string
  vm_index: string
  reminder_days?: 0 | 1 | 3
  reserved: boolean
  starts_at: string
  ends_at: string
}
export interface Stock extends Named {
  power_available?: boolean
  binding_identity?: string
  maintenance_reason?: string
  maintenance_by?: string | null
  maintenance_at?: string | null
  host_name: string
  host_id: string
  vm_index: string
  state: string
  device_state: string
  reminder_days?: 0 | 1 | 3
  reserved: boolean
  ready: boolean
  tenant: string | null
  ends_at: string | null
  rental_id: string | null
  fault_at: string | null
  recovered_at: string | null
  last_fault: string
  fault_kind: string
}
export interface Host extends Named {
  alias?: string
  online: boolean
  enabled: boolean
  last_seen: number | null
  discovery_ok: boolean
  version: string | null
  latest_version: string
  update_state: string
  update_detail: string
  version_changed_at: string | null
  update_checked_at: string | null
  manual_update: boolean
  auto_pool: boolean
  template_ready: boolean
  tested_templates: string[]
  recycle_template: string
  wake?: boolean
  job_status?: string
  job_kind?: string
  job_detail?: string
  ops: {
    power?: boolean
    auto_discover?: boolean
    templates?: string[]
    metrics?: {
      cpu_percent?: number
      memory_used: number
      memory_total: number
      disk_used: number
      disk_total: number
    }
  }
}
export interface Plan extends Named {
  cents: number
  enabled: boolean
  instructions: string
}
export interface Order {
  id: string
  username: string
  renew_id: string | null
  created_at: string
  confirmed_at: string | null
  cancelled_at: string | null
  vm_index: string | null
  cents: number
  instructions: string
  receipt?: string | null
  ends_at: string | null
}
export interface Shop {
  plans: Plan[]
  orders: Order[]
}

export interface Tenant extends User {
  nickname: string
  contact: string
  note: string
  profile_version: number
  deleted_at: string | null
  pending_order: boolean
  leases: { vm_index: string; host_name: string; name: string; ends_at: string }[]
}
