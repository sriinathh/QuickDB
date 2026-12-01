const rawApiBase = (import.meta.env.VITE_API_BASE_URL as string | undefined) ?? "";
const normalizedApiBase = rawApiBase.trim().replace(/\/+$/, "");

export const appConfig = {
  apiBaseUrl: normalizedApiBase,
  displayHttpUrl:
    ((import.meta.env.VITE_DEFAULT_HTTP_URL as string | undefined) ?? "").trim() ||
    normalizedApiBase ||
    "http://localhost:7070",
  wireHost:
    ((import.meta.env.VITE_WIRE_HOST as string | undefined) ?? "").trim() || "localhost",
  wirePort:
    Number(((import.meta.env.VITE_WIRE_PORT as string | undefined) ?? "").trim()) || 7071,
} as const;
