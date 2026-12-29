import { api } from "../../../../../shared/api";
import type { Connection } from "../../../../../shared/schema";
import { needsConnectorReconnect } from "../permissions/connector-access";

export const isConnected = (account: Connection) => account.status === "active" && !needsConnectorReconnect(account);
export const disconnect = (account: Connection) => api(`/connections/${account.id}`, undefined, "DELETE");
