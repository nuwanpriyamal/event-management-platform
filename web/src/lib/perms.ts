import type { Event } from "@/api/client";

/**
 * Whether the signed-in user may do something on this event. The list comes
 * from the server (my_permissions), built from the same role_permissions
 * table it enforces, so the UI never hard-codes what a role may do. Hiding a
 * button is only a courtesy: the server checks every request anyway.
 */
export const can = (event: Pick<Event, "my_permissions">, permission: string) => event.my_permissions.includes(permission);
