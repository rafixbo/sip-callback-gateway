// Flask JSON API (panel/app.py /api/*) — same origin, session cookie auth.
export type Status = {
  ok: boolean;
  store: Record<string, unknown>;
  has_sip_pass: boolean;
  egress_ip: string;
  egress_country: string;
  egress_country_code: string;
  egress_bd: boolean;
  log: string;
};

export type GatewayUser = { username: string; enabled: boolean; created: string };

export type SipTrunk = {
  id: string;
  sip_host: string;
  sip_user: string;
  max_calls: number;
  enabled: boolean;
  created: string;
};

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const r = await fetch(path, { ...init, headers: { "Content-Type": "application/json", ...(init?.headers || {}) } });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error((data as { error?: string }).error || `HTTP ${r.status}`);
  return data as T;
}

export const api = {
  login: (password: string) => req<{ ok: boolean }>("/api/login", { method: "POST", body: JSON.stringify({ password }) }),
  logout: () => req<{ ok: boolean }>("/api/logout", { method: "POST", body: "{}" }),
  status: () => req<Status>("/api/status"),
  save: (store: Record<string, unknown>) => req<{ ok: boolean; message: string }>("/api/save", { method: "POST", body: JSON.stringify(store) }),
  checkSip: () => req<{ ok: boolean; output: string }>("/api/check-sip", { method: "POST", body: "{}" }),
  callTwo: (a: string, b: string) =>
    req<{ ok: boolean; output?: string; message?: string; egress_ip?: string; egress_country?: string }>("/api/call-two", {
      method: "POST",
      body: JSON.stringify({ a, b }),
    }),
  users: () => req<{ ok: boolean; users: GatewayUser[] }>("/api/users"),
  createUser: (username: string, password: string) =>
    req<{ ok: boolean; users: GatewayUser[] }>("/api/users", {
      method: "POST",
      body: JSON.stringify({ username, password }),
    }),
  toggleUser: (username: string) =>
    req<{ ok: boolean; users: GatewayUser[] }>(`/api/users/${encodeURIComponent(username)}/toggle`, {
      method: "POST",
      body: "{}",
    }),
  deleteUser: (username: string) =>
    req<{ ok: boolean; users: GatewayUser[] }>(`/api/users/${encodeURIComponent(username)}`, {
      method: "DELETE",
    }),
  trunks: () => req<{ ok: boolean; trunks: SipTrunk[] }>("/api/trunks"),
  createTrunk: (sip_host: string, sip_user: string, sip_pass: string, max_calls: number) =>
    req<{ ok: boolean; trunks: SipTrunk[] }>("/api/trunks", {
      method: "POST",
      body: JSON.stringify({ sip_host, sip_user, sip_pass, max_calls }),
    }),
  toggleTrunk: (id: string) =>
    req<{ ok: boolean; trunks: SipTrunk[] }>(`/api/trunks/${encodeURIComponent(id)}/toggle`, {
      method: "POST",
      body: "{}",
    }),
  deleteTrunk: (id: string) =>
    req<{ ok: boolean; trunks: SipTrunk[] }>(`/api/trunks/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),
};
