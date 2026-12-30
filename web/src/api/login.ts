import { auth } from "./client";

// Ory Kratos native (API) login flow, through the same-origin /kratos proxy.
// The resulting session token is sent as X-Session-Token; the API validates
// it with Kratos on every request (cached briefly). No custom auth here.
export async function login(identifier: string, password: string) {
  const flow = await fetch("/kratos/self-service/login/api").then((r) => r.json());
  const res = await fetch(`/kratos/self-service/login?flow=${encodeURIComponent(flow.id)}`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ method: "password", identifier, password }),
  });
  const body = await res.json();
  if (!res.ok || !body.session_token) {
    const msg = body?.ui?.messages?.[0]?.text ?? body?.error?.reason ?? "Login failed";
    throw new Error(msg);
  }
  auth.set(body.session_token);
}

export async function logout() {
  const token = auth.token;
  auth.set(null);
  if (token)
    await fetch("/kratos/self-service/logout/api", {
      method: "DELETE",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ session_token: token }),
    }).catch(() => {});
}
