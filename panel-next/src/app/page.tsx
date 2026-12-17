"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Alert, AppBar, Box, Button, Card, CardContent, Chip, Container, Dialog,
  DialogActions, DialogContent, DialogTitle, Divider, Drawer, IconButton,
  LinearProgress, List, ListItemButton, ListItemIcon, ListItemText, Menu,
  MenuItem, Snackbar, Stack, Switch, Table, TableBody, TableCell, TableHead,
  TableRow, TextField, Toolbar, Tooltip, Typography, useMediaQuery,
} from "@mui/material";
import { ThemeProvider, createTheme } from "@mui/material/styles";
import CssBaseline from "@mui/material/CssBaseline";
import DashboardIcon from "@mui/icons-material/Dashboard";
import RouterIcon from "@mui/icons-material/Router";
import PeopleIcon from "@mui/icons-material/People";
import CallIcon from "@mui/icons-material/Call";
import HistoryIcon from "@mui/icons-material/History";
import SettingsIcon from "@mui/icons-material/Settings";
import DialpadIcon from "@mui/icons-material/Dialpad";
import RouteIcon from "@mui/icons-material/Route";
import BarChartIcon from "@mui/icons-material/BarChart";
import TerminalIcon from "@mui/icons-material/Terminal";
import NotificationsIcon from "@mui/icons-material/Notifications";
import Badge from "@mui/material/Badge";
import Checkbox from "@mui/material/Checkbox";
import MenuIcon from "@mui/icons-material/Menu";
import DarkModeIcon from "@mui/icons-material/DarkMode";
import LightModeIcon from "@mui/icons-material/LightMode";
import DeleteIcon from "@mui/icons-material/Delete";
import PersonAddIcon from "@mui/icons-material/PersonAdd";
import TuneIcon from "@mui/icons-material/Tune";
import RestartAltIcon from "@mui/icons-material/RestartAlt";
import SearchIcon from "@mui/icons-material/Search";
import CircleIcon from "@mui/icons-material/Circle";

type Trunk = { id: string; sip_host: string; sip_user: string; max_calls: number; active: number; enabled: boolean; registered: boolean; assigned_to?: string[] };
type GwUser = { username: string; enabled: boolean; max_minutes: number; used_seconds: number; max_concurrent: number; registered_from: string; assigned_trunk: string; allow_fallback: boolean; max_call_seconds: number; blocked_prefixes: string; allowed_prefixes: string };
type ActiveCall = { user: string; dest: string; trunk: string; answered: boolean; duration_sec: number };
type Cdr = { user: string; dest: string; trunk: string; start: string; duration_sec: number };
type Section = "dashboard" | "trunks" | "users" | "calls" | "history" | "settings" | "numbers" | "routing" | "analytics" | "logs";

async function api(path: string, opts?: RequestInit) {
  const r = await fetch(path, { headers: { "Content-Type": "application/json" }, ...opts });
  return { status: r.status, data: await r.json().catch(() => ({})) };
}
const fmtDur = (s: number) => `${Math.floor((s || 0) / 60)}m ${String((s || 0) % 60).padStart(2, "0")}s`;
const mono = { fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" } as const;

function StatusChip({ ok, label }: { ok: boolean; label: string }) {
  return (
    <Chip size="small" variant="outlined" color={ok ? "success" : "default"}
      icon={<CircleIcon sx={{ fontSize: 9 }} />} label={label} sx={{ fontWeight: 700 }} />
  );
}

export default function Page() {
  const prefersDark = useMediaQuery("(prefers-color-scheme: dark)");
  const [dark, setDark] = useState<boolean | null>(null);
  const isDark = dark ?? prefersDark;
  useEffect(() => {
    const saved = localStorage.getItem("sip-theme");
    if (saved) setDark(saved === "dark");
  }, []);
  const theme = useMemo(() => createTheme({
    palette: {
      mode: isDark ? "dark" : "light",
      primary: { main: "#D9345E", contrastText: "#fff" },
      background: isDark ? { default: "#141013", paper: "#1E181C" } : { default: "#F7F3F5", paper: "#FFFFFF" },
      success: { main: isDark ? "#66BB6A" : "#2E7D32" },
      warning: { main: "#ED6C02" },
      error: { main: isDark ? "#EF5350" : "#C62828" },
    },
    shape: { borderRadius: 12 },
    typography: { fontFamily: "Inter, 'Segoe UI', system-ui, Roboto, sans-serif", button: { textTransform: "none", fontWeight: 700 } },
    components: {
      MuiCard: { styleOverrides: { root: { borderRadius: 12, boxShadow: "0 2px 12px rgba(43,18,32,.08)", border: isDark ? "1px solid #33272D" : "1px solid #EDE3E7" } } },
      MuiButton: { styleOverrides: { root: { borderRadius: 8 } } },
      MuiTextField: { styleOverrides: { root: { "& .MuiOutlinedInput-root": { borderRadius: 8 } } } },
    },
  }), [isDark]);

  const [logged, setLogged] = useState(false);
  const [pw, setPw] = useState("");
  const [lerr, setLerr] = useState("");
  const [section, setSection] = useState<Section>("dashboard");
  const [drawer, setDrawer] = useState(false);
  const [query, setQuery] = useState("");
  const [toast, setToast] = useState("");
  const [trunks, setTrunks] = useState<Trunk[]>([]);
  const [users, setUsers] = useState<GwUser[]>([]);
  const [calls, setCalls] = useState<ActiveCall[]>([]);
  const [cdr, setCdr] = useState<Cdr[]>([]);
  const [online, setOnline] = useState(true);
  const [thost, setThost] = useState("sip.example.com");
  const [tuser, setTuser] = useState("");
  const [tpass, setTpass] = useState("");
  const [tmax, setTmax] = useState(2);
  const [terr, setTerr] = useState("");
  const [uname, setUname] = useState("");
  const [upass, setUpass] = useState("");
  const [umaxmin, setUmaxmin] = useState(0);
  const [umaxconc, setUmaxconc] = useState(0);
  const [uassigned, setUassigned] = useState("");
  const [ufallback, setUfallback] = useState(false);
  const [umaxcall, setUmaxcall] = useState(0);
  const [ublocked, setUblocked] = useState("");
  const [uallowed, setUallowed] = useState("");
  const [uerr, setUerr] = useState("");
  const [editUser, setEditUser] = useState<GwUser | null>(null);
  const [emin, setEmin] = useState(0);
  const [econc, setEconc] = useState(0);
  const [eassigned, setEassigned] = useState("");
  const [efallback, setEfallback] = useState(false);
  const [emaxcall, setEmaxcall] = useState(0);
  const [eblocked, setEblocked] = useState("");
  const [eallowed, setEallowed] = useState("");
  const [confirmDel, setConfirmDel] = useState<{ kind: string; id: string; label: string } | null>(null);
  const [logs, setLogs] = useState<string[]>([]);
  const [bellAnchor, setBellAnchor] = useState<null | HTMLElement>(null);
  const [cardView, setCardView] = useState(false);
  const [selected, setSelected] = useState<string[]>([]);

  const refresh = useCallback(async () => {
    try {
      const r = await api("/api/status");
      if (r.status === 401) { setLogged(false); return; }
      setOnline(true);
      setTrunks(r.data.trunks || []);
      setUsers(r.data.users || []);
      setCalls(r.data.active_calls || []);
      setCdr(r.data.cdr || []);
      const lr = await api("/api/logs");
      if (lr.data.lines) setLogs(lr.data.lines);
    } catch { setOnline(false); }
  }, []);

  useEffect(() => { api("/api/status").then((r) => { if (r.status === 200) setLogged(true); }).catch(() => {}); }, []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        document.getElementById("global-search")?.focus();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  useEffect(() => {
    if (!logged) return;
    refresh();
    const t = setInterval(refresh, 2000);
    return () => clearInterval(t);
  }, [logged, refresh]);

  const login = async () => {
    const r = await api("/api/login", { method: "POST", body: JSON.stringify({ password: pw }) });
    if (r.data.ok) setLogged(true); else setLerr(r.data.error || "Login failed. Check the password and try again.");
  };
  const addTrunk = async () => {
    const r = await api("/api/trunks", { method: "POST", body: JSON.stringify({ sip_host: thost, sip_user: tuser, sip_pass: tpass, max_calls: tmax }) });
    setTerr(r.data.ok ? "" : r.data.error || "Could not add the trunk. Try again.");
    if (r.data.ok) { setTuser(""); setTpass(""); setToast("Trunk added"); refresh(); }
  };
  const addUser = async () => {
    const r = await api("/api/users", { method: "POST", body: JSON.stringify({ username: uname, password: upass, max_minutes: umaxmin, max_concurrent: umaxconc, assigned_trunk: uassigned, allow_fallback: ufallback, max_call_seconds: umaxcall, blocked_prefixes: ublocked, allowed_prefixes: uallowed }) });
    setUerr(r.data.ok ? "" : r.data.error || "Could not create the user. Try again.");
    if (r.data.ok) { setUname(""); setUpass(""); setToast("User created"); refresh(); }
  };
  const saveLimit = async () => {
    if (!editUser) return;
    const r = await api(`/api/users/${editUser.username}/limit`, { method: "POST", body: JSON.stringify({ max_minutes: emin, max_concurrent: econc, assigned_trunk: eassigned, allow_fallback: efallback, max_call_seconds: emaxcall, blocked_prefixes: eblocked, allowed_prefixes: eallowed }) });
    if (!r.data.ok) { setToast(r.data.error || "Could not save. Try again."); return; }
    setEditUser(null); setToast("Limits saved"); refresh();
  };
  const doDelete = async () => {
    if (!confirmDel) return;
    if (confirmDel.kind === "trunk") await api(`/api/trunks/${confirmDel.id}`, { method: "DELETE" });
    else await api(`/api/users/${confirmDel.id}`, { method: "DELETE" });
    setConfirmDel(null); setToast("Deleted"); refresh();
  };

  const q = query.trim().toLowerCase();
  const fTrunks = trunks.filter((t) => !q || `${t.sip_user} ${t.sip_host}`.toLowerCase().includes(q));
  const fUsers = users.filter((u) => !q || u.username.toLowerCase().includes(q));
  const registered = trunks.filter((t) => t.registered).length;
  const totalUsed = users.reduce((a, u) => a + (u.used_seconds || 0), 0);

  const nav: { id: Section; label: string; icon: React.ReactNode }[] = [
    { id: "dashboard", label: "Dashboard", icon: <DashboardIcon /> },
    { id: "trunks", label: "Trunks", icon: <RouterIcon /> },
    { id: "users", label: "Gateway users", icon: <PeopleIcon /> },
    { id: "numbers", label: "Numbers (DIDs)", icon: <DialpadIcon /> },
    { id: "routing", label: "Call routing", icon: <RouteIcon /> },
    { id: "calls", label: "Live calls", icon: <CallIcon /> },
    { id: "analytics", label: "Analytics", icon: <BarChartIcon /> },
    { id: "logs", label: "Logs", icon: <TerminalIcon /> },
    { id: "history", label: "Call history", icon: <HistoryIcon /> },
    { id: "settings", label: "Settings", icon: <SettingsIcon /> },
  ];

  const sidebar = (
    <Box sx={{ width: 232, p: 2, height: "100%", display: "flex", flexDirection: "column" }}>
      <Stack direction="row" spacing={1.5} alignItems="center" sx={{ px: 1, py: 1.5 }}>
        <Box sx={{ width: 38, height: 38, borderRadius: 2.5, bgcolor: "primary.main", color: "#fff", display: "grid", placeItems: "center" }}>
          <RouterIcon />
        </Box>
        <Box>
          <Typography fontWeight={800} lineHeight={1.15}>SIP Admin</Typography>
          <Typography variant="caption" color="text.secondary">Gateway console</Typography>
        </Box>
      </Stack>
      <List sx={{ mt: 1 }}>
        {nav.map((n) => (
          <ListItemButton key={n.id} selected={section === n.id} aria-current={section === n.id}
            onClick={() => { setSection(n.id); setDrawer(false); }}
            sx={{ borderRadius: 2, mb: 0.5, borderLeft: "3px solid transparent",
              "&.Mui-selected": { borderLeftColor: "primary.main", bgcolor: "action.selected" } }}>
            <ListItemIcon sx={{ minWidth: 38 }}>{n.icon}</ListItemIcon>
            <ListItemText primary={n.label} />
            {n.id === "calls" && calls.length > 0 && <Chip size="small" color="success" label={calls.length} />}
          </ListItemButton>
        ))}
      </List>
      <Box sx={{ mt: "auto", px: 1 }}>
        <Chip size="small" color={online ? "success" : "warning"} variant="outlined"
          icon={<CircleIcon sx={{ fontSize: 9 }} />} label={online ? "Live" : "Reconnecting"} sx={{ fontWeight: 700 }} />
        <Typography variant="caption" display="block" color="text.secondary" sx={{ mt: 1, ...mono }}>
          example.com (UDP, no port needed)
        </Typography>
      </Box>
    </Box>
  );

  const statCard = (label: string, value: string | number, sub: string) => (
    <Card sx={{ flex: "1 1 160px", borderTop: "4px solid", borderTopColor: "primary.main" }}>
      <CardContent>
        <Typography variant="overline" color="text.secondary" fontWeight={700}>{label}</Typography>
        <Typography variant="h4" fontWeight={800}>{value}</Typography>
        <Typography variant="body2" color="text.secondary">{sub}</Typography>
      </CardContent>
    </Card>
  );

  const userSettingsFields = (
    assigned: string, setAssigned: (v: string) => void,
    fallback: boolean, setFallback: (v: boolean) => void,
    maxCall: number, setMaxCall: (v: number) => void,
    blocked: string, setBlocked: (v: string) => void,
    allowed: string, setAllowed: (v: string) => void,
  ) => (
    <>
      <TextField fullWidth select label="Assigned trunk" value={assigned}
        onChange={(e) => setAssigned(e.target.value)}
        helperText="A dedicated trunk is reserved for its assigned group. Shared pool users never use it; inbound calls ring all group members.">
        <MenuItem value="">Shared pool</MenuItem>
        {trunks.map((t) => {
          const members = t.assigned_to || [];
          return (
            <MenuItem key={t.id} value={t.sip_user}>
              {t.sip_user}@{t.sip_host}{members.length ? ` (dedicated to ${members.join(", ")})` : " (dedicated)"}
            </MenuItem>
          );
        })}
      </TextField>
      {!!assigned && (
        <Stack direction="row" justifyContent="space-between" alignItems="center">
          <Box>
            <Typography fontWeight={700}>Allow fallback to shared pool</Typography>
            <Typography variant="body2" color="text.secondary">
              If the assigned trunk is busy or offline, use a shared pool trunk instead of failing the call.
            </Typography>
          </Box>
          <Switch checked={fallback} inputProps={{ "aria-label": "Allow fallback" }}
            onChange={(e) => setFallback(e.target.checked)} />
        </Stack>
      )}
      <TextField fullWidth label="Max call duration in seconds (0 = unlimited)" type="number" value={maxCall}
        onChange={(e) => setMaxCall(parseInt(e.target.value) || 0)} inputProps={{ min: 0 }} />
      <TextField fullWidth label="Blocked prefixes (comma separated)" value={blocked}
        onChange={(e) => setBlocked(e.target.value)}
        helperText="Example: 013, 096. Matching numbers are rejected, even free numbers." />
      <TextField fullWidth label="Allowed prefixes (comma separated, empty = allow all)" value={allowed}
        onChange={(e) => setAllowed(e.target.value)}
        helperText="Example: 013, 017, 096. If set, only matching numbers can be called." />
    </>
  );

  const trunkRows = (
    <Table size="small">
      <TableHead>
        <TableRow>
          <TableCell>SIP trunk</TableCell><TableCell>Status</TableCell>
          <TableCell>Channels</TableCell><TableCell align="right">Actions</TableCell>
        </TableRow>
      </TableHead>
      <TableBody>
        {fTrunks.map((t) => (
          <TableRow key={t.id} hover>
            <TableCell>
              <Typography fontWeight={700} sx={mono}>{t.sip_user}@{t.sip_host}</Typography>
              <Chip size="small" color={t.assigned_to?.length ? "primary" : "default"} variant="outlined"
                label={t.assigned_to?.length ? `Dedicated to ${t.assigned_to.join(", ")}` : "Shared pool"}
                sx={{ fontWeight: 700, mt: 0.5 }} />
            </TableCell>
            <TableCell>
              <StatusChip ok={t.registered} label={t.enabled ? (t.registered ? "Registered" : "Registering") : "Disabled"} />
            </TableCell>
            <TableCell sx={{ minWidth: 130 }}>
              <Typography variant="body2">{t.active} / {t.max_calls}</Typography>
              <LinearProgress variant="determinate" value={Math.min(100, (t.active / Math.max(1, t.max_calls)) * 100)}
                sx={{ height: 6, borderRadius: 99, mt: 0.5 }} />
            </TableCell>
            <TableCell align="right">
              <Tooltip title={t.enabled ? "Disable trunk" : "Enable trunk"}>
                <Switch checked={t.enabled} inputProps={{ "aria-label": "Toggle trunk" }}
                  onChange={async () => { await api(`/api/trunks/${t.id}/toggle`, { method: "POST" }); refresh(); }} />
              </Tooltip>
              <Tooltip title="Delete trunk">
                <IconButton color="error" aria-label="Delete trunk"
                  onClick={() => setConfirmDel({ kind: "trunk", id: t.id, label: `${t.sip_user}@${t.sip_host}` })}>
                  <DeleteIcon />
                </IconButton>
              </Tooltip>
            </TableCell>
          </TableRow>
        ))}
        {fTrunks.length === 0 && (
          <TableRow><TableCell colSpan={4}>
            <Typography color="text.secondary">{q ? `No trunks match "${query}".` : "No trunks yet. Add your first trunk below."}</Typography>
          </TableCell></TableRow>
        )}
      </TableBody>
    </Table>
  );

  const userRows = (
    <Stack divider={<Divider />}>
      {fUsers.map((u) => (
        <Stack key={u.username} direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" sx={{ py: 1.5 }}>
          <Box sx={{ flex: "1 1 220px", minWidth: 0 }}>
            <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap">
              <Typography fontWeight={700}>{u.username}</Typography>
              <Chip size="small" color={u.assigned_trunk ? "primary" : "default"} variant="outlined"
                label={u.assigned_trunk ? `Dedicated: ${u.assigned_trunk}` : "Shared pool"} sx={{ fontWeight: 700 }} />
            </Stack>
            <Typography variant="body2" color="text.secondary">
              Used {fmtDur(u.used_seconds)}{u.max_minutes ? ` / ${u.max_minutes} min limit` : " · Unlimited"}
              {u.max_concurrent ? ` · Max ${u.max_concurrent} calls` : ""}
              {u.max_call_seconds ? ` · Max ${u.max_call_seconds}s per call` : ""}
              {u.assigned_trunk && u.allow_fallback ? " · Fallback on" : ""}
              {u.registered_from ? ` · Registered ${u.registered_from}` : " · Not registered"}
            </Typography>
            {!!u.max_minutes && (
              <LinearProgress variant="determinate" sx={{ mt: 1, height: 8, borderRadius: 99, maxWidth: 320 }}
                value={Math.min(100, (u.used_seconds / (u.max_minutes * 60)) * 100)} />
            )}
          </Box>
          <Stack direction="row" spacing={0.5} alignItems="center" flexWrap="wrap">
            <StatusChip ok={u.enabled} label={u.enabled ? "Enabled" : "Disabled"} />
            <Switch checked={u.enabled} inputProps={{ "aria-label": "Toggle user" }}
              onChange={async () => { await api(`/api/users/${u.username}/toggle`, { method: "POST" }); refresh(); }} />
            <Button startIcon={<TuneIcon />} onClick={() => {
              setEditUser(u); setEmin(u.max_minutes); setEconc(u.max_concurrent);
              setEassigned(u.assigned_trunk || ""); setEfallback(!!u.allow_fallback);
              setEmaxcall(u.max_call_seconds || 0); setEblocked(u.blocked_prefixes || "");
              setEallowed(u.allowed_prefixes || "");
            }}>Limit</Button>
            <Button startIcon={<RestartAltIcon />} onClick={async () => {
              await api(`/api/users/${u.username}/reset-usage`, { method: "POST" }); setToast("Usage reset"); refresh();
            }}>Reset</Button>
            <IconButton color="error" aria-label="Delete user"
              onClick={() => setConfirmDel({ kind: "user", id: u.username, label: u.username })}>
              <DeleteIcon />
            </IconButton>
          </Stack>
        </Stack>
      ))}
      {fUsers.length === 0 && (
        <Typography color="text.secondary" sx={{ py: 2 }}>{q ? `No users match "${query}".` : "No gateway users yet."}</Typography>
      )}
    </Stack>
  );

  const callsList = (
    <Stack divider={<Divider />}>
      {calls.map((c, i) => (
        <Stack key={i} direction="row" justifyContent="space-between" alignItems="center" sx={{ py: 1.5 }}>
          <Box>
            <Typography fontWeight={700}>{c.user} → <span style={mono}>{c.dest}</span></Typography>
            <Typography variant="body2" color="text.secondary">Trunk {c.trunk || "-"}</Typography>
          </Box>
          <StatusChip ok={c.answered} label={c.answered ? fmtDur(c.duration_sec) : "Ringing"} />
        </Stack>
      ))}
      {calls.length === 0 && <Typography color="text.secondary" sx={{ py: 2 }}>No calls right now.</Typography>}
    </Stack>
  );

  const historyList = (
    <Stack divider={<Divider />}>
      {cdr.map((c, i) => (
        <Stack key={i} direction="row" justifyContent="space-between" alignItems="center" sx={{ py: 1.5 }}>
          <Box>
            <Typography fontWeight={700}>{c.user} → <span style={mono}>{c.dest}</span></Typography>
            <Typography variant="body2" color="text.secondary">{c.start} · Trunk {c.trunk || "-"}</Typography>
          </Box>
          <Chip label={fmtDur(c.duration_sec)} />
        </Stack>
      ))}
      {cdr.length === 0 && <Typography color="text.secondary" sx={{ py: 2 }}>No call history yet.</Typography>}
    </Stack>
  );

  const addTrunkForm = (
    <Stack spacing={2.5} sx={{ mt: 2.5 }}>
      <TextField fullWidth label="SIP host" value={thost} onChange={(e) => setThost(e.target.value)} />
      <TextField fullWidth label="SIP number / username" value={tuser} onChange={(e) => setTuser(e.target.value)} />
      <TextField fullWidth label="SIP password" type="password" value={tpass} onChange={(e) => setTpass(e.target.value)} />
      <TextField fullWidth label="Max simultaneous calls" type="number" value={tmax}
        onChange={(e) => setTmax(parseInt(e.target.value) || 1)} inputProps={{ min: 1, max: 100 }} />
      {terr && <Alert severity="error">{terr}</Alert>}
      <Button fullWidth variant="contained" size="large" onClick={addTrunk}>Add SIP trunk</Button>
    </Stack>
  );

  const addUserForm = (
    <Stack spacing={2.5} sx={{ mt: 2.5 }}>
      <TextField fullWidth label="Username" value={uname} onChange={(e) => setUname(e.target.value)} />
      <TextField fullWidth label="Password (min 6 characters)" type="password" value={upass} onChange={(e) => setUpass(e.target.value)} />
      <TextField fullWidth label="Minute limit (0 = unlimited)" type="number" value={umaxmin}
        onChange={(e) => setUmaxmin(parseInt(e.target.value) || 0)} inputProps={{ min: 0 }} />
      <TextField fullWidth label="Max simultaneous calls (0 = unlimited)" type="number" value={umaxconc}
        onChange={(e) => setUmaxconc(parseInt(e.target.value) || 0)} inputProps={{ min: 0 }} />
      {userSettingsFields(uassigned, setUassigned, ufallback, setUfallback, umaxcall, setUmaxcall, ublocked, setUblocked, uallowed, setUallowed)}
      {uerr && <Alert severity="error">{uerr}</Alert>}
      <Button fullWidth variant="contained" size="large" startIcon={<PersonAddIcon />} onClick={addUser}>Create user</Button>
    </Stack>
  );

  return (
    <ThemeProvider theme={theme}>
      <CssBaseline />
      {!logged ? (
        <Box sx={{ minHeight: "100vh", display: "grid", placeItems: "center", p: 2, bgcolor: "background.default" }}>
          <Card sx={{ width: "100%", maxWidth: 420 }}>
            <CardContent sx={{ p: 4 }}>
              <Stack direction="row" spacing={1.5} alignItems="center" sx={{ mb: 2 }}>
                <Box sx={{ width: 42, height: 42, borderRadius: 2.5, bgcolor: "primary.main", color: "#fff", display: "grid", placeItems: "center" }}>
                  <RouterIcon />
                </Box>
                <Box>
                  <Typography variant="h6" fontWeight={800} lineHeight={1.15}>SIP Admin Panel</Typography>
                  <Typography variant="body2" color="text.secondary">Sign in to manage your gateway</Typography>
                </Box>
              </Stack>
              <TextField fullWidth type="password" label="Admin password" value={pw}
                onChange={(e) => setPw(e.target.value)} onKeyDown={(e) => e.key === "Enter" && login()} />
              {lerr && <Alert severity="error" sx={{ mt: 2 }}>{lerr}</Alert>}
              <Button fullWidth variant="contained" size="large" sx={{ mt: 2.5 }} onClick={login}>Login</Button>
            </CardContent>
          </Card>
        </Box>
      ) : (
        <Box sx={{ display: "flex", minHeight: "100vh", bgcolor: "background.default" }}>
          <Box component="nav" sx={{ display: { xs: "none", md: "block" }, width: 232, flexShrink: 0,
            borderRight: "1px solid", borderColor: "divider", bgcolor: "background.paper",
            position: "sticky", top: 0, height: "100vh" }}>
            {sidebar}
          </Box>
          <Drawer open={drawer} onClose={() => setDrawer(false)} sx={{ display: { md: "none" } }}>
            {sidebar}
          </Drawer>
          <Box sx={{ flex: 1, minWidth: 0 }}>
            <AppBar position="sticky" elevation={0} color="inherit"
              sx={{ bgcolor: "background.paper", borderBottom: "1px solid", borderColor: "divider" }}>
              <Toolbar sx={{ gap: 1.5 }}>
                <IconButton sx={{ display: { md: "none" } }} aria-label="Open menu" onClick={() => setDrawer(true)}>
                  <MenuIcon />
                </IconButton>
                <Typography variant="h6" fontWeight={800} sx={{ textTransform: "capitalize" }}>
                  {nav.find((n) => n.id === section)?.label}
                </Typography>
                <Chip size="small" label="Production" color="primary" variant="outlined" sx={{ fontWeight: 700, display: { xs: "none", sm: "inline-flex" } }} />
                <Box sx={{ flexGrow: 1 }} />
                <TextField id="global-search" size="small" placeholder="Search… (Ctrl+K)" value={query}
                  onChange={(e) => setQuery(e.target.value)} sx={{ width: { xs: 150, sm: 240 } }}
                  InputProps={{ startAdornment: <SearchIcon sx={{ mr: 1, color: "text.secondary" }} /> }} />
                <Tooltip title="Notifications">
                  <IconButton aria-label="Notifications" onClick={(e) => setBellAnchor(e.currentTarget)}>
                    <Badge badgeContent={trunks.filter((t) => t.enabled && !t.registered).length} color="error">
                      <NotificationsIcon />
                    </Badge>
                  </IconButton>
                </Tooltip>
                <Menu anchorEl={bellAnchor} open={!!bellAnchor} onClose={() => setBellAnchor(null)}>
                  {trunks.filter((t) => t.enabled && !t.registered).map((t) => (
                    <MenuItem key={t.id} onClick={() => { setSection("trunks"); setBellAnchor(null); }}>
                      Trunk {t.sip_user} is not registered
                    </MenuItem>
                  ))}
                  {trunks.every((t) => !t.enabled || t.registered) && (
                    <MenuItem onClick={() => setBellAnchor(null)}>All trunks healthy</MenuItem>
                  )}
                </Menu>
                <Tooltip title={isDark ? "Light theme" : "Dark theme"}>
                  <IconButton aria-label="Toggle theme" onClick={() => {
                    const next = !isDark; setDark(next);
                    localStorage.setItem("sip-theme", next ? "dark" : "light");
                  }}>
                    {isDark ? <LightModeIcon /> : <DarkModeIcon />}
                  </IconButton>
                </Tooltip>
              </Toolbar>
            </AppBar>
            <Container maxWidth="lg" sx={{ py: 3, px: { xs: 2, sm: 3 },
              "@keyframes fadeSlide": { from: { opacity: 0, transform: "translateY(8px)" }, to: { opacity: 1, transform: "none" } },
              "& > *": { animation: "fadeSlide .22s ease both" },
              "@media (prefers-reduced-motion: reduce)": { "& > *": { animation: "none" } } }}>
              {!online && <Alert severity="warning" sx={{ mb: 2 }}>Reconnecting. Showing the last data received.</Alert>}
              {section === "dashboard" && (
                <Stack spacing={3}>
                  <Stack direction="row" spacing={2} flexWrap="wrap" useFlexGap>
                    {statCard("SIP trunks", trunks.length, `${registered} registered`)}
                    {statCard("Live calls", calls.length, "Refreshing every 2 seconds")}
                    {statCard("Gateway users", users.length, `${users.filter((u) => u.registered_from).length} registered`)}
                    {statCard("Minutes used", fmtDur(totalUsed), "Across all users")}
                  </Stack>
                  <Card><CardContent>
                    <Typography variant="h6" fontWeight={800}>Trunk health</Typography>
                    <Box sx={{ overflowX: "auto" }}>{trunkRows}</Box>
                  </CardContent></Card>
                  <Card><CardContent>
                    <Typography variant="h6" fontWeight={800}>Live active calls</Typography>
                    {callsList}
                  </CardContent></Card>
                </Stack>
              )}
              {section === "trunks" && (
                <Card><CardContent>
                  <Typography variant="h6" fontWeight={800}>SIP trunks</Typography>
                  <Typography color="text.secondary">Calls go out through a free trunk. Set the max simultaneous calls per SIP.</Typography>
                  <Box sx={{ overflowX: "auto" }}>{trunkRows}</Box>
                  {addTrunkForm}
                </CardContent></Card>
              )}
              {section === "users" && (
                <Card><CardContent>
                  <Typography variant="h6" fontWeight={800}>Gateway users</Typography>
                  <Typography color="text.secondary">Users sign in with these credentials in PortSIP / Groundwire. Caller ID is the trunk number.</Typography>
                  {userRows}
                  {addUserForm}
                </CardContent></Card>
              )}
              {section === "calls" && (
                <Card><CardContent>
                  <Typography variant="h6" fontWeight={800}>Live active calls</Typography>
                  <Typography color="text.secondary">Refreshing every 2 seconds.</Typography>
                  {callsList}
                </CardContent></Card>
              )}
              {section === "history" && (
                <Card><CardContent>
                  <Typography variant="h6" fontWeight={800}>Call history</Typography>
                  <Typography color="text.secondary">Last 50 calls.</Typography>
                  {historyList}
                </CardContent></Card>
              )}
              {section === "numbers" && (
                <Card><CardContent>
                  <Typography variant="h6" fontWeight={800}>Numbers (DIDs)</Typography>
                  <Typography color="text.secondary">Caller ID numbers from your SIP trunks.</Typography>
                  <Stack divider={<Divider />}>
                    {trunks.map((t) => (
                      <Stack key={t.id} direction="row" justifyContent="space-between" alignItems="center" sx={{ py: 1.5 }}>
                        <Box>
                          <Typography fontWeight={700} sx={mono}>{t.sip_user}</Typography>
                          <Typography variant="body2" color="text.secondary">{t.sip_host} · Bangladesh</Typography>
                          <Chip size="small" color={t.assigned_to?.length ? "primary" : "default"} variant="outlined"
                            label={t.assigned_to?.length ? `Dedicated to ${t.assigned_to.join(", ")}` : "Shared pool"}
                            sx={{ fontWeight: 700, mt: 0.5 }} />
                        </Box>
                        <StatusChip ok={t.registered} label={t.registered ? "Active" : "Inactive"} />
                      </Stack>
                    ))}
                    {trunks.length === 0 && <Typography color="text.secondary" sx={{ py: 2 }}>No numbers yet. Add a trunk first.</Typography>}
                  </Stack>
                </CardContent></Card>
              )}
              {section === "routing" && (
                <Card><CardContent>
                  <Typography variant="h6" fontWeight={800}>Call routing</Typography>
                  <Typography color="text.secondary" sx={{ mb: 2 }}>
                    A dedicated trunk can be assigned to a group of users. Group members always call through
                    that assigned SIP number, and shared pool users never use it. Inbound calls to a dedicated
                    number ring all registered group members at once; the first to answer wins. Shared pool
                    users use the least-loaded free shared trunk. If a dedicated trunk is busy, the call fails
                    unless fallback to the shared pool is enabled for that user.
                  </Typography>
                  <Stack spacing={1.5}>
                    {["Incoming gateway call", "Check blocked/allowed prefixes + minute, concurrent and per-call limits", "Use the user\u2019s dedicated trunk, or pick the least-loaded shared trunk", "Bridge voice both ways"].map((step, i) => (
                      <Stack key={step} direction="row" spacing={2} alignItems="center">
                        <Box sx={{ width: 32, height: 32, borderRadius: "50%", bgcolor: "primary.main", color: "#fff", display: "grid", placeItems: "center", fontWeight: 800 }}>{i + 1}</Box>
                        <Typography fontWeight={600}>{step}</Typography>
                      </Stack>
                    ))}
                  </Stack>
                </CardContent></Card>
              )}
              {section === "analytics" && (
                <Card><CardContent>
                  <Stack direction="row" justifyContent="space-between" alignItems="center">
                    <Box>
                      <Typography variant="h6" fontWeight={800}>Analytics</Typography>
                      <Typography color="text.secondary">Call durations from recent history.</Typography>
                    </Box>
                    <Button variant="outlined" onClick={() => {
                      const csv = "user,dest,trunk,start,duration_sec\n" + cdr.map((c) => [c.user, c.dest, c.trunk, c.start, c.duration_sec].join(",")).join("\n");
                      const a = document.createElement("a");
                      a.href = URL.createObjectURL(new Blob([csv], { type: "text/csv" }));
                      a.download = "call-history.csv"; a.click();
                    }}>Export CSV</Button>
                  </Stack>
                  <Stack spacing={1.5} sx={{ mt: 2 }}>
                    {cdr.slice(0, 15).map((c, i) => (
                      <Box key={i}>
                        <Stack direction="row" justifyContent="space-between">
                          <Typography variant="body2">{c.user} → {c.dest}</Typography>
                          <Typography variant="body2" color="text.secondary">{fmtDur(c.duration_sec)}</Typography>
                        </Stack>
                        <LinearProgress variant="determinate" sx={{ height: 10, borderRadius: 99 }}
                          value={Math.min(100, (c.duration_sec / Math.max(60, ...cdr.map((x) => x.duration_sec))) * 100)} />
                      </Box>
                    ))}
                    {cdr.length === 0 && <Typography color="text.secondary">No calls yet. Analytics will appear after the first call.</Typography>}
                  </Stack>
                </CardContent></Card>
              )}
              {section === "logs" && (
                <Card><CardContent>
                  <Typography variant="h6" fontWeight={800}>Logs</Typography>
                  <Typography color="text.secondary">Engine log, live. Newest at the bottom.</Typography>
                  <Box sx={{ mt: 2, p: 2, borderRadius: 2, bgcolor: isDark ? "#0D0A0C" : "#1E181C", color: "#E8DDE2",
                    maxHeight: 480, overflowY: "auto", ...mono, fontSize: 12, lineHeight: 1.7, whiteSpace: "pre-wrap", wordBreak: "break-all" }}>
                    {logs.length ? logs.join("\n") : "No log lines yet."}
                  </Box>
                </CardContent></Card>
              )}
              {section === "settings" && (
                <Card><CardContent>
                  <Typography variant="h6" fontWeight={800}>Settings</Typography>
                  <Stack spacing={2} sx={{ mt: 2 }}>
                    <Stack direction="row" justifyContent="space-between" alignItems="center">
                      <Box>
                        <Typography fontWeight={700}>Dark theme</Typography>
                        <Typography variant="body2" color="text.secondary">Remembered on this device.</Typography>
                      </Box>
                      <Switch checked={isDark} inputProps={{ "aria-label": "Dark theme" }} onChange={() => {
                        const next = !isDark; setDark(next);
                        localStorage.setItem("sip-theme", next ? "dark" : "light");
                      }} />
                    </Stack>
                    <Divider />
                    <Box>
                      <Typography fontWeight={700}>Gateway server</Typography>
                      <Typography variant="body2" color="text.secondary" sx={mono}>example.com · UDP · port not needed</Typography>
                      <Typography variant="body2" color="text.secondary">
                        Point PortSIP / Groundwire to this server with a gateway user account.
                      </Typography>
                    </Box>
                  </Stack>
                </CardContent></Card>
              )}
            </Container>
          </Box>
        </Box>
      )}

      <Dialog open={!!editUser} onClose={() => setEditUser(null)} fullWidth maxWidth="sm">
        <DialogTitle>Limits for {editUser?.username}</DialogTitle>
        <DialogContent>
          <Stack spacing={2.5} sx={{ mt: 1 }}>
            <TextField fullWidth label="Minute limit (0 = unlimited)" type="number" value={emin}
              onChange={(e) => setEmin(parseInt(e.target.value) || 0)} inputProps={{ min: 0 }} />
            <TextField fullWidth label="Max simultaneous calls (0 = unlimited)" type="number" value={econc}
              onChange={(e) => setEconc(parseInt(e.target.value) || 0)} inputProps={{ min: 0 }} />
            {userSettingsFields(eassigned, setEassigned, efallback, setEfallback, emaxcall, setEmaxcall, eblocked, setEblocked, eallowed, setEallowed)}
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setEditUser(null)}>Cancel</Button>
          <Button variant="contained" onClick={saveLimit}>Save limits</Button>
        </DialogActions>
      </Dialog>

      <Dialog open={!!confirmDel} onClose={() => setConfirmDel(null)} fullWidth maxWidth="xs">
        <DialogTitle>Delete {confirmDel?.label}?</DialogTitle>
        <DialogContent>
          <Typography color="text.secondary">
            This cannot be undone. {confirmDel?.kind === "trunk"
              ? "Calls will no longer go out through this trunk."
              : "This user will no longer be able to sign in or make calls."}
          </Typography>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setConfirmDel(null)}>Cancel</Button>
          <Button color="error" variant="contained" onClick={doDelete}>
            Delete {confirmDel?.kind}
          </Button>
        </DialogActions>
      </Dialog>

      <Snackbar open={!!toast} autoHideDuration={3500} onClose={() => setToast("")} message={toast}
        anchorOrigin={{ vertical: "bottom", horizontal: "right" }} />
    </ThemeProvider>
  );
}
