"use client";

// SIP gateway admin panel. Real engine API data only (same-origin /api/*).
// Flat pink #D9345E, Material 3 tonal surfaces, no gradients, no heavy shadows.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Alert, AppBar, Badge, BottomNavigation, BottomNavigationAction, Box, Button, Card, CardContent, Chip, Container, Dialog,
  DialogActions, DialogContent, DialogTitle, Divider, Drawer, FormControlLabel,
  IconButton, LinearProgress, List, ListItemButton, ListItemIcon, ListItemText,
  InputAdornment, Menu, MenuItem, Pagination, Paper, Radio, RadioGroup, Skeleton, Snackbar, Stack, Switch,
  Table, TableBody, TableCell, TableHead, TableRow, TextField, ToggleButton,
  ToggleButtonGroup, Toolbar, Tooltip, Typography, useMediaQuery,
} from "@mui/material";
import { ThemeProvider, createTheme } from "@mui/material/styles";
import CssBaseline from "@mui/material/CssBaseline";
import DashboardIcon from "@mui/icons-material/Dashboard";
import RouterIcon from "@mui/icons-material/Router";
import PeopleIcon from "@mui/icons-material/People";
import CallIcon from "@mui/icons-material/Call";
import CallMadeIcon from "@mui/icons-material/CallMade";
import CallReceivedIcon from "@mui/icons-material/CallReceived";
import HistoryIcon from "@mui/icons-material/History";
import SettingsIcon from "@mui/icons-material/Settings";
import DialpadIcon from "@mui/icons-material/Dialpad";
import RouteIcon from "@mui/icons-material/Route";
import BarChartIcon from "@mui/icons-material/BarChart";
import TerminalIcon from "@mui/icons-material/Terminal";
import NotificationsIcon from "@mui/icons-material/Notifications";
import MenuIcon from "@mui/icons-material/Menu";
import DarkModeIcon from "@mui/icons-material/DarkMode";
import LightModeIcon from "@mui/icons-material/LightMode";
import DeleteIcon from "@mui/icons-material/Delete";
import EditIcon from "@mui/icons-material/Edit";
import AddIcon from "@mui/icons-material/Add";
import PersonAddIcon from "@mui/icons-material/PersonAdd";
import TuneIcon from "@mui/icons-material/Tune";
import RestartAltIcon from "@mui/icons-material/RestartAlt";
import SearchIcon from "@mui/icons-material/Search";
import CircleIcon from "@mui/icons-material/Circle";
import ContentCopyIcon from "@mui/icons-material/ContentCopy";
import PauseIcon from "@mui/icons-material/Pause";
import PlayArrowIcon from "@mui/icons-material/PlayArrow";
import DownloadIcon from "@mui/icons-material/Download";
import KeyIcon from "@mui/icons-material/Key";
import AccountCircleIcon from "@mui/icons-material/AccountCircle";
import VisibilityIcon from "@mui/icons-material/Visibility";
import VisibilityOffIcon from "@mui/icons-material/VisibilityOff";
import MoreHorizIcon from "@mui/icons-material/MoreHoriz";

// ---------- types (typed fallbacks; production data is real) ----------
type Trunk = {
  id: string; sip_host: string; sip_user: string; max_calls: number; active: number;
  enabled: boolean; registered: boolean; relay_offline?: boolean;
  assigned_to?: string[]; api_user?: string; has_api_pass?: boolean;
  balance?: number | null; balance_checked_at?: string; balance_error?: string;
  api_base?: string; register_state?: string; last_register_error?: string;
  last_register_at?: string; last_register_code?: number;
  next_register_at?: string; register_retry_in_sec?: number;
};
type GwUser = {
  username: string; enabled: boolean; max_minutes: number; used_seconds: number;
  max_concurrent: number; registered_from: string; assigned_trunk: string;
  allow_fallback: boolean; max_call_seconds: number;
  blocked_prefixes: string; allowed_prefixes: string;
};
type ActiveCall = {
  user: string; dest: string; trunk: string; answered: boolean;
  duration_sec: number; direction?: string;
};
type Cdr = {
  user: string; dest: string; trunk: string; start: string; date?: string;
  started_at?: string; // UTC ISO from engine; display browser-local
  duration_sec: number; direction?: string;
};
// Times are stored/sent in UTC and shown in the browser timezone.
const cdrLocalDate = (c: Cdr) => {
  if (c.started_at) {
    const d = new Date(c.started_at);
    if (!isNaN(d.getTime())) return d.toLocaleDateString("en-CA");
  }
  return c.date || "";
};
const cdrWhen = (c: Cdr) => {
  if (c.started_at) {
    const d = new Date(c.started_at);
    if (!isNaN(d.getTime())) return `${d.toLocaleDateString("en-CA")} ${d.toLocaleTimeString([], { hour12: false })}`;
  }
  return `${c.date || ""} ${c.start}`.trim();
};
const fmtLogLine = (line: string) => {
  const m = line.match(/^(\d{4})\/(\d{2})\/(\d{2}) (\d{2}):(\d{2}):(\d{2}) (.*)$/);
  if (!m) return line;
  const d = new Date(Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]));
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())} ${m[7]}`;
};
// Paid minutes only: IVR codes (000-003 / configured balance code),
// free 0-taka numbers and inbound calls never count as paid minutes.
// Prefix list mirrors freeDest in engine-go/engine.go.
const FREE_DEST_PREFIXES = ["+8809649", "+88096", "09649", "096", "+100", "+123", "+131", "+16", "100", "123", "131", "16"];
const isPaidCdr = (c: Cdr, balanceCode: string) => {
  if ((c.direction || "outbound") === "inbound") return false;
  const dest = (c.dest || "").trim();
  if (dest === balanceCode || ["000", "001", "002", "003"].includes(dest)) return false;
  return !FREE_DEST_PREFIXES.some((p) => dest.startsWith(p));
};
type Section = "dashboard" | "trunks" | "numbers" | "users" | "calls" | "history"
  | "routing" | "analytics" | "logs" | "settings";
type ThemeMode = "system" | "light" | "dark";

const NAV: { id: Section; label: string; icon: React.ReactNode }[] = [
  { id: "dashboard", label: "Dashboard", icon: <DashboardIcon /> },
  { id: "trunks", label: "Trunks", icon: <RouterIcon /> },
  { id: "numbers", label: "Numbers", icon: <DialpadIcon /> },
  { id: "users", label: "Gateway users", icon: <PeopleIcon /> },
  { id: "calls", label: "Live calls", icon: <CallIcon /> },
  { id: "history", label: "Call history", icon: <HistoryIcon /> },
  { id: "routing", label: "Call routing", icon: <RouteIcon /> },
  { id: "analytics", label: "Analytics", icon: <BarChartIcon /> },
  { id: "logs", label: "Logs", icon: <TerminalIcon /> },
  { id: "settings", label: "Settings", icon: <SettingsIcon /> },
];

async function api(path: string, opts?: RequestInit) {
  const r = await fetch(path, { ...opts, headers: { "Content-Type": "application/json", "X-Panel-Request": "1", ...(opts?.headers || {}) } });
  return { status: r.status, data: await r.json().catch(() => ({})) };
}
const fmtDur = (s: number) =>
  `${Math.floor((s || 0) / 60)}m ${String((s || 0) % 60).padStart(2, "0")}s`;
const mono = { fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" } as const;
const relayMissing = "Server IP / relay token not set on the server yet (SERVER_IP and FRP_TOKEN). Set them in the server environment and restart the engine.";
const relayCmdSh = (ip: string, tok: string) =>
  ip && tok ? `wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- ${ip} ${tok}` : relayMissing;
const relayCmdPs = (ip: string, tok: string) =>
  ip && tok ? `irm https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.ps1 -OutFile $env:TEMP\\frpc-install.ps1; & $env:TEMP\\frpc-install.ps1 -Server ${ip} -Token ${tok}` : relayMissing;

// ---------- theme: M3 tonal surfaces around flat pink ----------
function buildTheme(dark: boolean) {
  return createTheme({
    palette: {
      mode: dark ? "dark" : "light",
      primary: {
        main: "#D9345E", light: dark ? "#FFB1C3" : "#F27A93",
        dark: "#B01E44", contrastText: "#FFFFFF",
      },
      secondary: { main: dark ? "#E2BDC4" : "#77565E", contrastText: dark ? "#442930" : "#FFFFFF" },
      background: dark
        ? { default: "#191114", paper: "#241A1E" }
        : { default: "#FFF8F9", paper: "#FFFFFF" },
      text: dark
        ? { primary: "#F1DEE2", secondary: "#D8C1C6" }
        : { primary: "#24181B", secondary: "#6E555B" },
      divider: dark ? "#3D2C32" : "#EBDCE0",
      success: { main: dark ? "#8BD48F" : "#2E7D32" },
      warning: { main: dark ? "#FFB86B" : "#B25E00" },
      error: { main: dark ? "#FFB4AB" : "#BA1A1A" },
      action: {
        hover: dark ? "rgba(255,177,195,0.08)" : "rgba(217,52,94,0.06)",
        selected: dark ? "rgba(217,52,94,0.28)" : "#FFD9E1",
        focus: dark ? "rgba(255,177,195,0.16)" : "rgba(217,52,94,0.14)",
      },
    },
    shape: { borderRadius: 12 },
    typography: {
      fontFamily: "Inter, 'Segoe UI', system-ui, Roboto, sans-serif",
      button: { textTransform: "none", fontWeight: 700 },
    },
    components: {
      MuiCssBaseline: {
        styleOverrides: {
          "html, body": { overflowX: "hidden", maxWidth: "100%" },
          "@media (max-width:600px)": { html: { fontSize: 17 } },
          "*, *::before, *::after": { boxSizing: "border-box" },
          "img, svg": { maxWidth: "100%" },
          "*:focus-visible": {
            outline: "2px solid #D9345E", outlineOffset: 2, borderRadius: 6,
          },
          "@media (prefers-reduced-motion: reduce)": {
            "*": { animation: "none !important", transition: "none !important" },
          },
        },
      },
      MuiCard: {
        styleOverrides: {
          root: {
            borderRadius: 16, boxShadow: "none",
            border: `1px solid ${dark ? "#3D2C32" : "#EBDCE0"}`,
            backgroundColor: dark ? "#241A1E" : "#FFFFFF",
          },
        },
      },
      MuiButton: { styleOverrides: { root: {
        borderRadius: 999, boxShadow: "none", minHeight: 44, paddingInline: 16,
        transition: "transform .15s ease, background-color .15s ease",
        "&:hover": { transform: "translateY(-1px)" },
        "&:active": { transform: "scale(.97)" },
      } } },
      MuiChip: { styleOverrides: { root: { fontWeight: 700 } } },
      MuiIconButton: { styleOverrides: { root: { minWidth: 44, minHeight: 44 } } },
      MuiToggleButton: { styleOverrides: { root: { minHeight: 44, paddingInline: 16 } } },
      MuiPaginationItem: { styleOverrides: { root: { minWidth: 44, minHeight: 44 } } },
      MuiCardContent: { styleOverrides: { root: {
        "@media (max-width:600px)": { padding: 16, "&:last-child": { paddingBottom: 16 } },
      } } },
      MuiTableCell: { styleOverrides: { root: {
        "@media (max-width:600px)": { padding: "8px 10px" },
      } } },
      MuiDialogContent: { styleOverrides: { root: {
        overflowY: "auto", WebkitOverflowScrolling: "touch",
        "@media (max-width:600px)": { paddingInline: 16 },
      } } },
      MuiDialogActions: { styleOverrides: { root: {
        flexWrap: "wrap", gap: 8, padding: "12px 16px 16px",
        "& > :not(style) ~ :not(style)": { marginLeft: 0 },
      } } },
      MuiDialog: { styleOverrides: { paper: {
        borderRadius: 20, boxShadow: "none",
        margin: 12, width: "calc(100% - 24px)", maxHeight: "calc(100dvh - 24px)",
        animation: "dialogIn .22s ease both",
        "@keyframes dialogIn": {
          from: { opacity: 0, transform: "scale(.96) translateY(8px)" },
          to: { opacity: 1, transform: "none" },
        },
      } } },
      MuiTextField: {
        styleOverrides: { root: { "& .MuiOutlinedInput-root": { borderRadius: 12 } } },
      },
      MuiListItemButton: { styleOverrides: { root: { borderRadius: 999, minHeight: 48 } } },
      MuiMenu: { styleOverrides: { paper: { maxWidth: "calc(100vw - 24px)" } } },
      MuiMenuItem: { styleOverrides: { root: { minHeight: 48, whiteSpace: "normal" } } },
    },
  });
}

function StatusChip({ ok, label, color }: { ok?: boolean; label: string; color?: "success" | "error" | "warning" | "default" | "primary" }) {
  return (
    <Chip size="small" variant="outlined" color={color ?? (ok ? "success" : "default")}
      icon={<CircleIcon sx={{ fontSize: 9 }} />} label={label} />
  );
}

function CountUp({ value }: { value: number }) {
  const [shown, setShown] = useState(0);
  const reduced = useMediaQuery("(prefers-reduced-motion: reduce)");
  useEffect(() => {
    if (reduced) { setShown(value); return; }
    const start = performance.now();
    let raf = 0;
    const step = (t: number) => {
      const k = Math.min(1, (t - start) / 600);
      setShown(Math.round(value * (1 - Math.pow(1 - k, 3))));
      if (k < 1) raf = requestAnimationFrame(step);
    };
    raf = requestAnimationFrame(step);
    return () => cancelAnimationFrame(raf);
  }, [value, reduced]);
  return <>{shown}</>;
}

function EmptyState({ text }: { text: string }) {
  return <Typography color="text.secondary" sx={{ py: 3, textAlign: "center" }}>{text}</Typography>;
}


// Fun login critter: pupils follow the username, paws cover the eyes
// while the password is typed, and one paw peeks when it is shown.
function LoginCritter({ look, covering, peeking }: { look: number; covering: boolean; peeking: boolean }) {
  const px = Math.max(-7, Math.min(7, look));
  const py = covering ? 1 : 4;
  const paw = "transform .45s cubic-bezier(.34,1.8,.5,1)";
  const leftPaw = covering ? "translate(40px,-52px) rotate(-14deg)" : "translate(0px,0px) rotate(0deg)";
  const rightPaw = covering
    ? (peeking ? "translate(-18px,-26px) rotate(20deg)" : "translate(-40px,-52px) rotate(14deg)")
    : "translate(0px,0px) rotate(0deg)";
  const beans = (cx: number, cy: number) => (
    <>
      <ellipse cx={cx} cy={cy + 5} rx="8.5" ry="6.5" fill="#FF8FAB" />
      <circle cx={cx - 11} cy={cy - 5} r="4.2" fill="#FF8FAB" />
      <circle cx={cx} cy={cy - 8.5} r="4.2" fill="#FF8FAB" />
      <circle cx={cx + 11} cy={cy - 5} r="4.2" fill="#FF8FAB" />
    </>
  );
  return (
    <Box sx={{ display: "flex", justifyContent: "center", mb: -0.5 }} aria-hidden="true">
      <style>{`
        @keyframes critterBob { 0%,100% { transform: translateY(0); } 50% { transform: translateY(-4px); } }
        @keyframes critterBlink { 0%,92%,100% { transform: scaleY(1); } 95% { transform: scaleY(.08); } }
        .critter-bob { animation: critterBob 3.2s ease-in-out infinite; transform-origin: 110px 170px; }
        .critter-eyes { animation: critterBlink 4.6s ease-in-out infinite; transform-origin: 110px 96px; }
        @media (prefers-reduced-motion: reduce) { .critter-bob, .critter-eyes { animation: none; } }
      `}</style>
      <svg width="196" height="168" style={{ maxWidth: "100%", height: "auto" }} viewBox="0 0 220 188" role="img" aria-label="Pink cat mascot">
        <g className="critter-bob">
          {/* ears: rounded triangles with inner pink */}
          <path d="M52 66 Q34 18 44 12 Q56 6 88 34 Q66 44 52 66Z" fill="#D9345E" />
          <path d="M168 66 Q186 18 176 12 Q164 6 132 34 Q154 44 168 66Z" fill="#D9345E" />
          <path d="M56 54 Q47 28 51 24 Q58 20 76 36 Q63 42 56 54Z" fill="#FFB3C6" />
          <path d="M164 54 Q173 28 169 24 Q162 20 144 36 Q157 42 164 54Z" fill="#FFB3C6" />
          {/* round soft head */}
          <ellipse cx="110" cy="102" rx="82" ry="72" fill="#FFE3EC" />
          {/* forehead stripes */}
          <path d="M92 38 q3 10 0 18 M110 34 q0 11 0 19 M128 38 q-3 10 0 18"
            stroke="#F27A93" strokeWidth="5" fill="none" strokeLinecap="round" />
          {/* muzzle */}
          <ellipse cx="110" cy="126" rx="42" ry="30" fill="#FFF7FA" />
          {/* eyes */}
          <g className="critter-eyes">
            <ellipse cx="76" cy="96" rx="15" ry="16" fill="#FFFFFF" />
            <ellipse cx="144" cy="96" rx="15" ry="16" fill="#FFFFFF" />
            <g style={{ transform: `translate(${px}px,${py}px)`, transition: "transform .2s ease" }}>
              <circle cx="76" cy="96" r="8" fill="#33161F" />
              <circle cx="144" cy="96" r="8" fill="#33161F" />
              <circle cx="79" cy="92.5" r="2.8" fill="#FFFFFF" />
              <circle cx="147" cy="92.5" r="2.8" fill="#FFFFFF" />
              <circle cx="73.4" cy="99.6" r="1.4" fill="#FFFFFF" opacity=".85" />
              <circle cx="141.4" cy="99.6" r="1.4" fill="#FFFFFF" opacity=".85" />
            </g>
          </g>
          {/* blush */}
          <ellipse cx="52" cy="120" rx="13" ry="7.5" fill="#FF9EBB" opacity=".8" />
          <ellipse cx="168" cy="120" rx="13" ry="7.5" fill="#FF9EBB" opacity=".8" />
          {/* nose + mouth */}
          <path d="M102 116 Q110 111 118 116 Q114 123 110 123 Q106 123 102 116Z" fill="#D9345E" />
          <path d="M110 123 Q110 131 101 131 M110 123 Q110 131 119 131"
            stroke="#33161F" strokeWidth="2.6" fill="none" strokeLinecap="round" />
          {/* whiskers */}
          <g stroke="#E58AA3" strokeWidth="2.2" strokeLinecap="round">
            <path d="M34 112 L58 117" /><path d="M36 128 L58 125" />
            <path d="M186 112 L162 117" /><path d="M184 128 L162 125" />
          </g>
          {/* paws with toe beans */}
          <g style={{ transform: leftPaw, transformOrigin: "36px 168px", transition: paw }}>
            <ellipse cx="36" cy="168" rx="24" ry="18" fill="#D9345E" />
            {beans(36, 164)}
          </g>
          <g style={{ transform: rightPaw, transformOrigin: "184px 168px", transition: paw }}>
            <ellipse cx="184" cy="168" rx="24" ry="18" fill="#D9345E" />
            {beans(184, 164)}
          </g>
        </g>
      </svg>
    </Box>
  );
}

export default function Page() {
  const prefersDark = useMediaQuery("(prefers-color-scheme: dark)");
  const [themeMode, setThemeMode] = useState<ThemeMode>("system");
  useEffect(() => {
    const saved = localStorage.getItem("sip-theme-mode") as ThemeMode | null;
    if (saved === "light" || saved === "dark" || saved === "system") setThemeMode(saved);
    else {
      const legacy = localStorage.getItem("sip-theme");
      if (legacy === "dark" || legacy === "light") setThemeMode(legacy);
    }
  }, []);
  const isDark = themeMode === "system" ? prefersDark : themeMode === "dark";
  const theme = useMemo(() => buildTheme(isDark), [isDark]);
  const isMobile = useMediaQuery(theme.breakpoints.down("sm"));
  const setMode = (m: ThemeMode) => {
    setThemeMode(m);
    localStorage.setItem("sip-theme-mode", m);
  };

  const [logged, setLogged] = useState(false);
  const [pw, setPw] = useState("");
  const [loginUser, setLoginUser] = useState("admin");
  const [adminUser, setAdminUser] = useState("admin");
  const [curPw, setCurPw] = useState("");
  const [newUser, setNewUser] = useState("");
  const [newPw, setNewPw] = useState("");
  const [confirmPw, setConfirmPw] = useState("");
  const [credErr, setCredErr] = useState("");
  const [lerr, setLerr] = useState("");
  const [loginFocus, setLoginFocus] = useState<"user" | "pass" | null>(null);
  const [showPw, setShowPw] = useState(false);
  const [section, setSection] = useState<Section>("dashboard");
  const [drawer, setDrawer] = useState(false);
  const [query, setQuery] = useState("");
  const [toast, setToast] = useState("");
  const [trunks, setTrunks] = useState<Trunk[]>([]);
  const [serverIp, setServerIp] = useState("");
  const [gatewayHost, setGatewayHost] = useState("");
  const [frpToken, setFrpToken] = useState("");
  const [users, setUsers] = useState<GwUser[]>([]);
  const [calls, setCalls] = useState<ActiveCall[]>([]);
  const [cdr, setCdr] = useState<Cdr[]>([]);
  const [logs, setLogs] = useState<string[]>([]);
  const [online, setOnline] = useState(true);
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [lastRefresh, setLastRefresh] = useState<Date | null>(null);
  const [tick, setTick] = useState(0);
  const [bellAnchor, setBellAnchor] = useState<null | HTMLElement>(null);
  const [balanceCode, setBalanceCode] = useState("000");
  const [checkingBalance, setCheckingBalance] = useState("");
  const [balanceEgressIp, setBalanceEgressIp] = useState("");
  const [balanceEgressCheckedAt, setBalanceEgressCheckedAt] = useState("");
  const [balanceEgressError, setBalanceEgressError] = useState("");

  // dialogs
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [paletteQuery, setPaletteQuery] = useState("");
  const [paletteIndex, setPaletteIndex] = useState(0);
  const [trunkDialog, setTrunkDialog] = useState<null | { mode: "add" } | { mode: "edit"; trunk: Trunk }>(null);
  const [apiDialog, setApiDialog] = useState<Trunk | null>(null);
  const [userDialog, setUserDialog] = useState(false);
  const [editUser, setEditUser] = useState<GwUser | null>(null);
  const [profileId, setProfileId] = useState<string | null>(null);
  const [confirmDel, setConfirmDel] = useState<{ kind: string; id: string; label: string } | null>(null);

  // trunk form
  const [tName, setTName] = useState("");
  const [thost, setThost] = useState("");
  const [providerHost, setProviderHost] = useState("");
  const providerHostDirty = useRef(false);
  const [tapiBase, setTapiBase] = useState("");
  const [aapiBase, setAapiBase] = useState("");
  const [showTpass, setShowTpass] = useState(false);
  const [tuser, setTuser] = useState("");
  const [tpass, setTpass] = useState("");
  const [tmax, setTmax] = useState(2);
  const [tenabled, setTenabled] = useState(true);
  const [tapiuser, setTapiuser] = useState("");
  const [tapipass, setTapipass] = useState("");
  const [terr, setTerr] = useState("");
  // api form
  const [auser, setAuser] = useState("");
  const [apass, setApass] = useState("");
  // user form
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
  // limit form
  const [emin, setEmin] = useState(0);
  const [econc, setEconc] = useState(0);
  const [eassigned, setEassigned] = useState("");
  const [efallback, setEfallback] = useState(false);
  const [emaxcall, setEmaxcall] = useState(0);
  const [eblocked, setEblocked] = useState("");
  const [eallowed, setEallowed] = useState("");
  // history
  const [histQuery, setHistQuery] = useState("");
  const [histDir, setHistDir] = useState("all");
  const [histPage, setHistPage] = useState(1);
  const [router, setRouter] = useState<{ connected?: boolean; egress_ip?: string; last_seen?: string }>({});
  // analytics
  const [analyticsRange, setAnalyticsRange] = useState<"daily" | "weekly">("daily");
  // logs
  const [logsPaused, setLogsPaused] = useState(false);
  const logBoxRef = useRef<HTMLDivElement | null>(null);

  const refresh = useCallback(async () => {
    try {
      const r = await api("/api/status");
      if (r.status === 401) { setLogged(false); return; }
      if (r.status !== 200) throw new Error(`HTTP ${r.status}`);
      setOnline(true);
      setLoadError("");
      setTrunks(r.data.trunks || []);
      setServerIp(r.data.server_ip || "");
      setGatewayHost(r.data.gateway_host || r.data.server_ip || "");
      setFrpToken(r.data.frp_token || "");
      setUsers(r.data.users || []);
      setCalls(r.data.active_calls || []);
      setCdr(r.data.cdr || []);
      if (r.data.balance_code) setBalanceCode(r.data.balance_code);
      // Never overwrite the provider host box while the user is typing:
      // status refreshes every 2s and would erase unsaved input.
      if (r.data.provider_host !== undefined && !providerHostDirty.current) setProviderHost(r.data.provider_host || "");
      setBalanceEgressIp(r.data.balance_egress_ip || "");
      setBalanceEgressCheckedAt(r.data.balance_egress_checked_at || "");
      setBalanceEgressError(r.data.balance_egress_error || "");
      setRouter(r.data.router || {});
      if (r.data.admin_username) { setAdminUser(r.data.admin_username); setNewUser(r.data.admin_username); }
      setLastRefresh(new Date());
      setLoaded(true);
      const lr = await api("/api/logs");
      if (lr.data.lines) setLogs(lr.data.lines);
    } catch {
      setOnline(false);
      if (!loaded) setLoadError("Could not reach the engine. Check the connection and retry.");
    }
  }, [loaded]);

  useEffect(() => {
    api("/api/status").then((r) => { if (r.status === 200) setLogged(true); }).catch(() => {});
  }, []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteQuery("");
        setPaletteIndex(0);
        setPaletteOpen(true);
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
  useEffect(() => {
    const t = setInterval(() => setTick((v) => v + 1), 1000);
    return () => clearInterval(t);
  }, []);
  useEffect(() => {
    if (section === "logs" && !logsPaused && logBoxRef.current) {
      logBoxRef.current.scrollTop = logBoxRef.current.scrollHeight;
    }
  }, [logs, section, logsPaused]);

  const login = async () => {
    const r = await api("/api/login", { method: "POST", body: JSON.stringify({ username: loginUser, password: pw }) });
    if (r.data.ok) { setLogged(true); setLerr(""); }
    else setLerr(r.data.error || "Login failed. Check the username and password and try again.");
  };

  const openAddTrunk = () => {
    setTName(""); setThost(providerHost || ""); setTuser(""); setTpass(""); setShowTpass(false); setTapiBase(providerHost ? `https://${providerHost}` : "");
    setTmax(2); setTenabled(true); setTapiuser(""); setTapipass(""); setTerr("");
    setTrunkDialog({ mode: "add" });
  };
  const openEditTrunk = (t: Trunk) => {
    setTName(t.sip_user); setThost(t.sip_host); setTuser(t.sip_user); setTpass("");
    setTmax(t.max_calls); setTenabled(t.enabled); setTerr(""); setShowTpass(false);
    setTrunkDialog({ mode: "edit", trunk: t });
  };
  const saveTrunk = async () => {
    if (!trunkDialog) return;
    if (trunkDialog.mode === "add") {
      const r = await api("/api/trunks", {
        method: "POST",
        body: JSON.stringify({
          sip_host: thost, sip_user: tuser, sip_pass: tpass, max_calls: tmax,
          api_user: tapiuser, api_pass: tapipass, api_base: tapiBase,
        }),
      });
      if (!r.data.ok) { setTerr(r.data.error || "Could not add the trunk. Try again."); return; }
      if (!tenabled) {
        const st = await api("/api/status");
        const created = (st.data.trunks || []).find((x: Trunk) => x.sip_user === tuser && x.sip_host === thost);
        if (created) await api(`/api/trunks/${created.id}/toggle`, { method: "POST" });
      }
      setToast("Trunk added");
    } else {
      const r = await api(`/api/trunks/${trunkDialog.trunk.id}/edit`, {
        method: "POST",
        body: JSON.stringify({
          sip_host: thost, sip_user: tuser, sip_pass: tpass,
          max_calls: tmax, enabled: tenabled,
        }),
      });
      if (!r.data.ok) { setTerr(r.data.error || "Could not save the trunk. Try again."); return; }
      setToast("Trunk saved");
    }
    setTrunkDialog(null);
    refresh();
  };
  const saveApi = async () => {
    if (!apiDialog) return;
    const r = await api(`/api/trunks/${apiDialog.id}/api`, {
      method: "POST", body: JSON.stringify({ api_user: auser, api_pass: apass, api_base: aapiBase }),
    });
    if (!r.data.ok) { setToast(r.data.error || "Could not save balance API credentials."); return; }
    setApiDialog(null);
    setToast("Balance API saved");
    refresh();
  };
  const addUser = async () => {
    const r = await api("/api/users", {
      method: "POST",
      body: JSON.stringify({
        username: uname, password: upass, max_minutes: umaxmin, max_concurrent: umaxconc,
        assigned_trunk: uassigned, allow_fallback: ufallback, max_call_seconds: umaxcall,
        blocked_prefixes: ublocked, allowed_prefixes: uallowed,
      }),
    });
    if (!r.data.ok) { setUerr(r.data.error || "Could not create the user. Try again."); return; }
    setUname(""); setUpass(""); setUerr("");
    setUserDialog(false);
    setToast("User created");
    refresh();
  };
  const saveLimit = async () => {
    if (!editUser) return;
    const r = await api(`/api/users/${editUser.username}/limit`, {
      method: "POST",
      body: JSON.stringify({
        max_minutes: emin, max_concurrent: econc, assigned_trunk: eassigned,
        allow_fallback: efallback, max_call_seconds: emaxcall,
        blocked_prefixes: eblocked, allowed_prefixes: eallowed,
      }),
    });
    if (!r.data.ok) { setToast(r.data.error || "Could not save. Try again."); return; }
    setEditUser(null);
    setToast("Limits saved");
    refresh();
  };
  const doDelete = async () => {
    if (!confirmDel) return;
    if (confirmDel.kind === "trunk") await api(`/api/trunks/${confirmDel.id}`, { method: "DELETE" });
    else await api(`/api/users/${confirmDel.id}`, { method: "DELETE" });
    setConfirmDel(null);
    setToast("Deleted");
    refresh();
  };
  const copyText = async (text: string, label: string) => {
    try { await navigator.clipboard.writeText(text); setToast(`${label} copied`); }
    catch { setToast(`Copy failed. Value: ${text}`); }
  };

  const q = query.trim().toLowerCase();
  const fTrunks = trunks.filter((t) => !q || `${t.sip_user} ${t.sip_host}`.toLowerCase().includes(q));
  const fUsers = users.filter((u) => !q || u.username.toLowerCase().includes(q));
  const registered = trunks.filter((t) => t.registered).length;
  const totalUsed = users.reduce((a, u) => a + (u.used_seconds || 0), 0);
  const alerts = trunks.filter((t) => t.enabled && !t.registered);

  // command palette items
  const paletteItems = useMemo(() => {
    const pq = paletteQuery.trim().toLowerCase();
    const items: { label: string; hint: string; action: () => void }[] = [
      ...NAV.map((n) => ({
        label: n.label, hint: "Section",
        action: () => { setSection(n.id); setDrawer(false); },
      })),
      ...trunks.map((t) => ({
        label: `${t.sip_user}@${t.sip_host}`, hint: "Trunk",
        action: () => { setSection("trunks"); setQuery(t.sip_user); },
      })),
      ...users.map((u) => ({
        label: u.username, hint: "Gateway user",
        action: () => { setSection("users"); setQuery(u.username); },
      })),
    ];
    return items.filter((i) => !pq || `${i.label} ${i.hint}`.toLowerCase().includes(pq));
  }, [paletteQuery, trunks, users]);

  const sidebar = (
    <Box sx={{ width: { xs: "min(82vw, 280px)", md: 240 }, p: 2, height: "100%", display: "flex", flexDirection: "column" }}
      component="nav" aria-label="Main">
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
        {NAV.map((n) => {
          const active = section === n.id;
          return (
            <ListItemButton key={n.id} selected={active} aria-current={active ? "page" : undefined}
              onClick={() => { setSection(n.id); setDrawer(false); }}
              sx={{
                borderRadius: 999, mb: 0.5, px: 2,
                "&.Mui-selected": {
                  bgcolor: "primary.main", color: "primary.contrastText",
                  "&:hover": { bgcolor: "primary.dark" },
                  "& .MuiListItemIcon-root": { color: "primary.contrastText" },
                },
              }}>
              <ListItemIcon sx={{ minWidth: 38 }}>{n.icon}</ListItemIcon>
              <ListItemText primary={n.label} primaryTypographyProps={{ fontWeight: active ? 800 : 600 }} />
              {n.id === "calls" && calls.length > 0 && (
                <Chip size="small" color={active ? "default" : "success"} label={calls.length} />
              )}
            </ListItemButton>
          );
        })}
      </List>
      <Box sx={{ mt: "auto", px: 1 }}>
        <StatusChip ok={online} label={online ? "Live" : "Reconnecting"} color={online ? "success" : "warning"} />
        <Typography variant="caption" display="block" color="text.secondary" sx={{ mt: 1, ...mono }}>
          your server address (UDP, no port needed)
        </Typography>
      </Box>
    </Box>
  );

  const statCard = (label: string, value: string | number, sub: string, index = 0) => (
    <Card sx={{ flex: { xs: "1 1 100%", sm: "1 1 160px" }, minWidth: 0, animation: `fadeSlide .35s ease ${index * 70}ms both`,
      "@keyframes fadeSlide": { from: { opacity: 0, transform: "translateY(10px)" }, to: { opacity: 1, transform: "none" } } }}>
      <CardContent>
        <Typography variant="overline" color="text.secondary" fontWeight={700}>{label}</Typography>
        <Typography variant="h4" fontWeight={800}>{typeof value === "number" ? <CountUp value={value} /> : value}</Typography>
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

  const checkBalance = async (t: Trunk) => {
    setCheckingBalance(t.id);
    const r = await api(`/api/trunks/${t.id}/balance`, { method: "POST" });
    setCheckingBalance("");
    if (!r.data.ok) { setToast(r.data.error || "Balance check failed."); refresh(); return; }
    setToast(`Balance: ৳${Number(r.data.balance).toFixed(2)}`);
    refresh();
  };
  const balanceCell = (t: Trunk) => (
    <Stack spacing={0.25} sx={{ minWidth: 118 }}>
      {!t.has_api_pass ? (
        <Typography variant="body2" color="text.secondary">No balance API</Typography>
      ) : t.balance === null || t.balance === undefined ? (
        <Typography variant="body2" color="text.secondary">Not checked yet</Typography>
      ) : (
        <Typography fontWeight={800} color="primary">৳{Number(t.balance).toFixed(2)}</Typography>
      )}
      {!!t.balance_checked_at && (
        <Typography variant="caption" color="text.secondary">
          Checked {new Date(t.balance_checked_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
        </Typography>
      )}
      {!!t.balance_error && (
        <Typography variant="caption" color="error">{t.balance_error}</Typography>
      )}
      {!!t.has_api_pass && (
        balanceEgressIp ? (
          <Typography variant="caption" color="text.secondary">
            Balance check IP: <b>{balanceEgressIp}</b> (router)
            {!!balanceEgressCheckedAt && ` · ${new Date(balanceEgressCheckedAt).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}`}
          </Typography>
        ) : (
          <Typography variant="caption" color="error">
            Balance check IP: unknown{balanceEgressError ? " (router check failed)" : " (not checked yet)"}
          </Typography>
        )
      )}
      <Button size="small" variant="outlined" disabled={!t.has_api_pass || checkingBalance === t.id}
        onClick={(e) => { e.stopPropagation(); checkBalance(t); }} sx={{ alignSelf: "flex-start", textTransform: "none" }}>
        {checkingBalance === t.id ? "Checking…" : "Check balance"}
      </Button>
    </Stack>
  );

  const trunkChips = (t: Trunk) => (
    <Stack direction="row" spacing={0.5} flexWrap="wrap" useFlexGap>
      <Chip size="small" color={t.assigned_to?.length ? "primary" : "default"} variant="outlined"
        label={t.assigned_to?.length ? `Dedicated to ${t.assigned_to.join(", ")}` : "Shared pool"} />
      {t.relay_offline
        ? <Chip size="small" color="error" label="Relay offline" />
        : <StatusChip ok={t.registered}
            label={!t.enabled ? "Disabled" : t.registered ? "Registered" : t.last_register_error ? "Register failed" : "Registering"} />}
      {!!t.last_register_error && !t.registered && (
        <Typography variant="caption" color="error" sx={{ width: "100%" }}>
          {t.last_register_error}
          {t.register_retry_in_sec ? ` · retry in ${t.register_retry_in_sec}s` : ""}
        </Typography>
      )}
      <Chip size="small" variant="outlined" color={t.has_api_pass ? "success" : "default"}
        label={t.has_api_pass ? "Balance API set" : "No balance API"} />
    </Stack>
  );


  // ---- mobile card layouts (under 600px): no scrolling tables ----
  const labelValue = (label: string, value: React.ReactNode) => (
    <Stack direction="row" justifyContent="space-between" alignItems="center" spacing={2}
      sx={{ py: 0.9, borderBottom: "1px solid", borderColor: "divider", "&:last-child": { borderBottom: "none" } }}>
      <Typography variant="body2" color="text.secondary" fontWeight={700}>{label}</Typography>
      <Box sx={{ textAlign: "right", minWidth: 0 }}>{value}</Box>
    </Stack>
  );
  const mobileCard = (key: string, children: React.ReactNode, onClick?: () => void) => (
    <Card key={key} onClick={onClick} sx={{ borderRadius: 4, cursor: onClick ? "pointer" : "default",
      borderColor: "divider", "&:active": onClick ? { transform: "scale(.99)" } : undefined,
      transition: "transform .12s ease" }}>
      <CardContent sx={{ p: 2.25, "&:last-child": { pb: 2.25 } }}>{children}</CardContent>
    </Card>
  );
  const trunkCards = (withActions: boolean) => (
    <Stack spacing={2}>
      {fTrunks.map((t) => mobileCard(t.id, (
        <Stack spacing={1}>
          <Stack direction="row" justifyContent="space-between" alignItems="flex-start" spacing={1}>
            <Box sx={{ minWidth: 0 }}>
              <Typography variant="h6" fontWeight={800} color="primary" sx={{ ...mono, wordBreak: "break-all", lineHeight: 1.25 }}>{t.sip_user}</Typography>
              <Typography variant="body2" color="text.secondary" sx={mono}>@{t.sip_host}</Typography>
            </Box>
            {withActions && (
              <Switch checked={t.enabled} inputProps={{ "aria-label": `Toggle trunk ${t.sip_user}` }}
                onClick={(e) => e.stopPropagation()}
                onChange={async () => { await api(`/api/trunks/${t.id}/toggle`, { method: "POST" }); refresh(); }} />
            )}
          </Stack>
          {trunkChips(t)}
          {labelValue("Channels", <Typography fontWeight={800}>{t.active} / {t.max_calls} in use</Typography>)}
          <LinearProgress variant="determinate" aria-label={`Channels ${t.active} of ${t.max_calls}`}
            value={Math.min(100, (t.active / Math.max(1, t.max_calls)) * 100)}
            sx={{ height: 10, borderRadius: 99 }} />
          {labelValue("Balance", balanceCell(t))}
          {labelValue("Assignment", <Typography fontWeight={700}>{t.assigned_to?.length ? t.assigned_to.join(", ") : "Shared pool"}</Typography>)}
          {withActions ? (
            <Box sx={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 1.25, pt: 1 }}>
              <Button variant="contained" size="large" startIcon={<AccountCircleIcon />}
                onClick={(e) => { e.stopPropagation(); setProfileId(t.id); }}>Profile</Button>
              <Button variant="outlined" size="large" startIcon={<EditIcon />}
                onClick={(e) => { e.stopPropagation(); openEditTrunk(t); }}>Edit</Button>
              <Button variant="outlined" size="large" startIcon={<KeyIcon />}
                onClick={(e) => { e.stopPropagation(); setAuser(t.api_user || ""); setApass(""); setAapiBase(t.api_base || (t.sip_host ? `https://${t.sip_host}` : "")); setApiDialog(t); }}>API</Button>
              <Button variant="outlined" color="error" size="large" startIcon={<DeleteIcon />}
                onClick={(e) => { e.stopPropagation(); setConfirmDel({ kind: "trunk", id: t.id, label: `${t.sip_user}@${t.sip_host}` }); }}>Delete</Button>
            </Box>
          ) : (
            <Button variant="outlined" size="large" fullWidth sx={{ mt: 1 }}
              onClick={(e) => { e.stopPropagation(); setProfileId(t.id); }}>View profile</Button>
          )}
        </Stack>
      ), () => setProfileId(t.id)))}
      {fTrunks.length === 0 && <EmptyState text={q ? `No trunks match "${query}".` : "No trunks yet. Add your first trunk."} />}
    </Stack>
  );

  const trunkTable = (withActions: boolean) => isMobile ? trunkCards(withActions) : (
    <Table size="small" aria-label="SIP trunks" sx={{ minWidth: 560 }}>
      <TableHead>
        <TableRow>
          <TableCell>SIP trunk</TableCell><TableCell>Status</TableCell>
          <TableCell>Channels</TableCell><TableCell>Balance</TableCell>
          {withActions && <TableCell align="right">Actions</TableCell>}
        </TableRow>
      </TableHead>
      <TableBody>
        {fTrunks.map((t) => (
          <TableRow key={t.id} hover onClick={() => setProfileId(t.id)} sx={{ cursor: "pointer" }}>
            <TableCell>
              <Typography fontWeight={700} color="primary" sx={mono}>{t.sip_user}@{t.sip_host}</Typography>
              <Typography variant="caption" color="text.secondary">Tap for profile</Typography>
            </TableCell>
            <TableCell>{trunkChips(t)}</TableCell>
            <TableCell sx={{ minWidth: 130 }}>
              <Typography variant="body2">{t.active} / {t.max_calls}</Typography>
              <LinearProgress variant="determinate" aria-label={`Channels ${t.active} of ${t.max_calls}`}
                value={Math.min(100, (t.active / Math.max(1, t.max_calls)) * 100)}
                sx={{ height: 6, borderRadius: 99, mt: 0.5 }} />
            </TableCell>
            <TableCell>{balanceCell(t)}</TableCell>
            {withActions && (
              <TableCell align="right" onClick={(e) => e.stopPropagation()}>
                <Stack direction="row" flexWrap="wrap" useFlexGap justifyContent="flex-end" alignItems="center">
                <Tooltip title="Trunk profile">
                  <IconButton color="primary" aria-label={`Profile of trunk ${t.sip_user}`} onClick={() => setProfileId(t.id)}>
                    <AccountCircleIcon />
                  </IconButton>
                </Tooltip>
                <Tooltip title={t.enabled ? "Disable trunk" : "Enable trunk"}>
                  <Switch checked={t.enabled} inputProps={{ "aria-label": `Toggle trunk ${t.sip_user}` }}
                    onChange={async () => { await api(`/api/trunks/${t.id}/toggle`, { method: "POST" }); refresh(); }} />
                </Tooltip>
                <Tooltip title="Edit trunk">
                  <IconButton aria-label={`Edit trunk ${t.sip_user}`} onClick={() => openEditTrunk(t)}>
                    <EditIcon />
                  </IconButton>
                </Tooltip>
                <Button size="small" startIcon={<KeyIcon />} onClick={() => {
                  setAuser(t.api_user || ""); setApass(""); setAapiBase(t.api_base || (t.sip_host ? `https://${t.sip_host}` : "")); setApiDialog(t);
                }}>API</Button>
                <Tooltip title="Delete trunk">
                  <IconButton color="error" aria-label={`Delete trunk ${t.sip_user}`}
                    onClick={() => setConfirmDel({ kind: "trunk", id: t.id, label: `${t.sip_user}@${t.sip_host}` })}>
                    <DeleteIcon />
                  </IconButton>
                </Tooltip>
                </Stack>
              </TableCell>
            )}
          </TableRow>
        ))}
        {fTrunks.length === 0 && (
          <TableRow><TableCell colSpan={withActions ? 5 : 4}>
            <EmptyState text={q ? `No trunks match "${query}".` : "No trunks yet. Add your first trunk."} />
          </TableCell></TableRow>
        )}
      </TableBody>
    </Table>
  );


  const userCards = (
    <Stack spacing={2}>
      {fUsers.map((u) => mobileCard(u.username, (
        <Stack spacing={1}>
          <Stack direction="row" justifyContent="space-between" alignItems="flex-start" spacing={1}>
            <Box sx={{ minWidth: 0 }}>
              <Typography variant="h6" fontWeight={800} sx={{ wordBreak: "break-all", lineHeight: 1.25 }}>{u.username}</Typography>
              <Typography variant="body2" color="text.secondary">{u.registered_from ? `Registered from ${u.registered_from}` : "Offline"}</Typography>
            </Box>
            <Switch checked={u.enabled} inputProps={{ "aria-label": `Toggle user ${u.username}` }}
              onChange={async () => { await api(`/api/users/${u.username}/toggle`, { method: "POST" }); refresh(); }} />
          </Stack>
          <Stack direction="row" spacing={0.75} flexWrap="wrap" useFlexGap>
            <Chip color={u.assigned_trunk ? "primary" : "default"} variant="outlined"
              label={u.assigned_trunk ? `Dedicated: ${u.assigned_trunk}` : "Shared pool"} />
            <StatusChip ok={!!u.registered_from} label={u.registered_from ? "Registered" : "Offline"} />
            <StatusChip ok={u.enabled} label={u.enabled ? "Enabled" : "Disabled"} />
          </Stack>
          {labelValue("Minutes used", <Typography fontWeight={800}>{fmtDur(u.used_seconds)}{u.max_minutes ? ` / ${u.max_minutes} min` : " · Unlimited"}</Typography>)}
          {!!u.max_minutes && (
            <LinearProgress variant="determinate" aria-label="Minute usage"
              sx={{ height: 10, borderRadius: 99 }}
              value={Math.min(100, (u.used_seconds / (u.max_minutes * 60)) * 100)} />
          )}
          {labelValue("Max calls", <Typography fontWeight={700}>{u.max_concurrent || "Unlimited"}</Typography>)}
          {labelValue("Per-call cap", <Typography fontWeight={700}>{u.max_call_seconds ? `${u.max_call_seconds}s` : "Unlimited"}</Typography>)}
          {!!u.assigned_trunk && labelValue("Fallback", <Typography fontWeight={700}>{u.allow_fallback ? "On" : "Off"}</Typography>)}
          <Box sx={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 1.25, pt: 1 }}>
            <Button variant="contained" size="large" startIcon={<TuneIcon />} onClick={() => {
              setEditUser(u); setEmin(u.max_minutes); setEconc(u.max_concurrent);
              setEassigned(u.assigned_trunk || ""); setEfallback(!!u.allow_fallback);
              setEmaxcall(u.max_call_seconds || 0); setEblocked(u.blocked_prefixes || "");
              setEallowed(u.allowed_prefixes || "");
            }}>Limits</Button>
            <Button variant="outlined" size="large" startIcon={<RestartAltIcon />} onClick={async () => {
              await api(`/api/users/${u.username}/reset-usage`, { method: "POST" });
              setToast("Usage reset"); refresh();
            }}>Reset usage</Button>
            <Button variant="outlined" color="error" size="large" startIcon={<DeleteIcon />}
              sx={{ gridColumn: "1 / -1" }}
              onClick={() => setConfirmDel({ kind: "user", id: u.username, label: u.username })}>Delete user</Button>
          </Box>
        </Stack>
      )))}
      {fUsers.length === 0 && <EmptyState text={q ? `No users match "${query}".` : "No gateway users yet. Add the first user."} />}
    </Stack>
  );

  const userRows = isMobile ? userCards : (
    <Stack divider={<Divider />}>
      {fUsers.map((u) => (
        <Stack key={u.username} direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" sx={{ py: 1.5 }}>
          <Box sx={{ flex: "1 1 220px", minWidth: 0 }}>
            <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" useFlexGap>
              <Typography fontWeight={700}>{u.username}</Typography>
              <Chip size="small" color={u.assigned_trunk ? "primary" : "default"} variant="outlined"
                label={u.assigned_trunk ? `Dedicated: ${u.assigned_trunk}` : "Shared pool"} />
              <StatusChip ok={!!u.registered_from} label={u.registered_from ? "Registered" : "Offline"} />
            </Stack>
            <Typography variant="body2" color="text.secondary">
              Used {fmtDur(u.used_seconds)}{u.max_minutes ? ` / ${u.max_minutes} min limit` : " · Unlimited minutes"}
              {u.max_concurrent ? ` · Max ${u.max_concurrent} calls` : ""}
              {u.max_call_seconds ? ` · Max ${u.max_call_seconds}s per call` : ""}
              {u.assigned_trunk && u.allow_fallback ? " · Fallback on" : ""}
              {u.registered_from ? ` · Registered from ${u.registered_from}` : ""}
            </Typography>
            {!!u.max_minutes && (
              <LinearProgress variant="determinate" aria-label="Minute usage"
                sx={{ mt: 1, height: 8, borderRadius: 99, maxWidth: 320 }}
                value={Math.min(100, (u.used_seconds / (u.max_minutes * 60)) * 100)} />
            )}
          </Box>
          <Stack direction="row" spacing={0.5} alignItems="center" flexWrap="wrap" useFlexGap sx={{ width: { xs: "100%", sm: "auto" } }}>
            <StatusChip ok={u.enabled} label={u.enabled ? "Enabled" : "Disabled"} />
            <Switch checked={u.enabled} inputProps={{ "aria-label": `Toggle user ${u.username}` }}
              onChange={async () => { await api(`/api/users/${u.username}/toggle`, { method: "POST" }); refresh(); }} />
            <Button startIcon={<TuneIcon />} onClick={() => {
              setEditUser(u); setEmin(u.max_minutes); setEconc(u.max_concurrent);
              setEassigned(u.assigned_trunk || ""); setEfallback(!!u.allow_fallback);
              setEmaxcall(u.max_call_seconds || 0); setEblocked(u.blocked_prefixes || "");
              setEallowed(u.allowed_prefixes || "");
            }}>Limits</Button>
            <Button startIcon={<RestartAltIcon />} onClick={async () => {
              await api(`/api/users/${u.username}/reset-usage`, { method: "POST" });
              setToast("Usage reset"); refresh();
            }}>Reset usage</Button>
            <IconButton color="error" aria-label={`Delete user ${u.username}`}
              onClick={() => setConfirmDel({ kind: "user", id: u.username, label: u.username })}>
              <DeleteIcon />
            </IconButton>
          </Stack>
        </Stack>
      ))}
      {fUsers.length === 0 && (
        <EmptyState text={q ? `No users match "${query}".` : "No gateway users yet. Add the first user."} />
      )}
    </Stack>
  );

  const directionChip = (dir?: string) => (
    <Chip size="small" variant="outlined" color={dir === "inbound" ? "primary" : "default"}
      icon={dir === "inbound" ? <CallReceivedIcon /> : <CallMadeIcon />}
      label={dir === "inbound" ? "Inbound" : "Outbound"} />
  );

  // ticking duration: server duration + seconds since last refresh
  const liveDuration = (c: ActiveCall) => {
    void tick;
    const extra = lastRefresh ? Math.max(0, Math.floor((Date.now() - lastRefresh.getTime()) / 1000)) : 0;
    return (c.duration_sec || 0) + (c.answered ? extra : 0);
  };

  const callsTable = () => isMobile ? callsCards : (
    <Table size="small" aria-label="Live calls" sx={{ minWidth: 520 }}>
      <TableHead>
        <TableRow>
          <TableCell>Caller</TableCell><TableCell>Callee</TableCell>
          <TableCell>Direction</TableCell><TableCell>Trunk</TableCell>
          <TableCell align="right">Duration</TableCell>
        </TableRow>
      </TableHead>
      <TableBody>
        {calls.map((c, i) => (
          <TableRow key={i} hover>
            <TableCell><Typography fontWeight={700}>{c.user}</Typography></TableCell>
            <TableCell sx={mono}>{c.dest}</TableCell>
            <TableCell>{directionChip(c.direction)}</TableCell>
            <TableCell sx={mono}>{c.trunk || "-"}</TableCell>
            <TableCell align="right">
              <StatusChip ok={c.answered} label={c.answered ? fmtDur(liveDuration(c)) : "Ringing"} />
            </TableCell>
          </TableRow>
        ))}
        {calls.length === 0 && (
          <TableRow><TableCell colSpan={5}><EmptyState text="No calls right now." /></TableCell></TableRow>
        )}
      </TableBody>
    </Table>
  );


  const callsCards = (
    <Stack spacing={2}>
      {calls.map((c, i) => mobileCard(String(i), (
        <Stack spacing={1}>
          <Stack direction="row" justifyContent="space-between" alignItems="center" spacing={1}>
            <Typography variant="h6" fontWeight={800} sx={{ wordBreak: "break-all", lineHeight: 1.25 }}>{c.user}</Typography>
            <StatusChip ok={c.answered} label={c.answered ? fmtDur(liveDuration(c)) : "Ringing"} />
          </Stack>
          {labelValue("Callee", <Typography fontWeight={700} sx={{ ...mono, wordBreak: "break-all" }}>{c.dest}</Typography>)}
          {labelValue("Direction", directionChip(c.direction))}
          {labelValue("Trunk", <Typography fontWeight={700} sx={mono}>{c.trunk || "-"}</Typography>)}
          {labelValue("Duration", <Typography fontWeight={800} color="primary">{c.answered ? fmtDur(liveDuration(c)) : "Ringing…"}</Typography>)}
        </Stack>
      )))}
      {calls.length === 0 && <EmptyState text="No calls right now." />}
    </Stack>
  );

  const refreshIndicator = (
    <Stack direction="row" spacing={1} alignItems="center">
      <CircleIcon sx={{
        fontSize: 10, color: online ? "success.main" : "warning.main",
        animation: "pulseDot 2s ease-in-out infinite",
        "@keyframes pulseDot": { "0%,100%": { opacity: 1 }, "50%": { opacity: 0.35 } },
      }} />
      <Typography variant="body2" color="text.secondary">
        Auto-refresh every 2 seconds{lastRefresh ? ` · updated ${lastRefresh.toLocaleTimeString()}` : ""}
      </Typography>
    </Stack>
  );

  // ---- call history: search + direction filter + pagination ----
  const histFiltered = cdr.filter((c) => {
    const hq = histQuery.trim().toLowerCase();
    if (histDir !== "all" && (c.direction || "outbound") !== histDir) return false;
    if (!hq) return true;
    return `${c.user} ${c.dest} ${c.trunk} ${cdrWhen(c)}`.toLowerCase().includes(hq);
  });
  const HIST_PER_PAGE = 10;
  const histPages = Math.max(1, Math.ceil(histFiltered.length / HIST_PER_PAGE));
  const histPageSafe = Math.min(histPage, histPages);
  const histRows = histFiltered.slice((histPageSafe - 1) * HIST_PER_PAGE, histPageSafe * HIST_PER_PAGE);

  // ---- analytics: aggregate CDR duration by day or week ----
  const analyticsData = useMemo(() => {
    const map = new Map<string, { seconds: number; calls: number }>();
    for (const c of cdr) {
      if (!isPaidCdr(c, balanceCode)) continue;
      const date = cdrLocalDate(c) || "Unknown";
      let key = date;
      if (analyticsRange === "weekly" && /^\d{4}-\d{2}-\d{2}$/.test(date)) {
        const d = new Date(`${date}T00:00:00`);
        const day = (d.getDay() + 6) % 7; // Monday start
        d.setDate(d.getDate() - day);
        key = `Week of ${d.toISOString().slice(0, 10)}`;
      }
      const cur = map.get(key) || { seconds: 0, calls: 0 };
      cur.seconds += c.duration_sec || 0;
      cur.calls += 1;
      map.set(key, cur);
    }
    return [...map.entries()]
      .map(([label, v]) => ({ label, ...v }))
      .sort((a, b) => a.label.localeCompare(b.label))
      .slice(-14);
  }, [cdr, analyticsRange, balanceCode]);
  const analyticsMax = Math.max(60, ...analyticsData.map((d) => d.seconds));

  const exportCsv = () => {
    const esc = (v: string | number) => `"${String(v ?? "").replace(/"/g, '""')}"`;
    const csv = "date,start,user,dest,trunk,direction,duration_sec\n" +
      cdr.map((c) => [cdrLocalDate(c), cdrWhen(c).slice(11), c.user, c.dest, c.trunk, c.direction || "outbound", c.duration_sec].map(esc).join(",")).join("\n");
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([csv], { type: "text/csv" }));
    a.download = "call-history.csv";
    a.click();
    URL.revokeObjectURL(a.href);
  };

  const logColor = (line: string) => {
    const l = line.toLowerCase();
    if (l.includes("error") || l.includes("failed") || l.includes("offline") || l.includes(" 5")) return "#FFB4AB";
    if (l.includes("warn") || l.includes("no response") || l.includes("retry")) return "#FFD9A0";
    if (l.includes("registered") || l.includes("bridged") || l.includes(" ok") || l.includes("200")) return "#A5D6A7";
    if (l.includes("dtmf") || l.includes("ivr")) return "#FFB1C3";
    return "#E8DDE2";
  };

  const sectionBody = () => {
    if (!loaded && loadError) {
      return (
        <Card><CardContent>
          <Alert severity="error" action={<Button color="inherit" onClick={refresh}>Retry</Button>}>
            {loadError}
          </Alert>
        </CardContent></Card>
      );
    }
    if (!loaded) {
      return (
        <Stack spacing={2} aria-label="Loading">
          <Stack direction="row" spacing={2} flexWrap="wrap" useFlexGap>
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} variant="rounded" height={110} sx={{ flex: { xs: "1 1 100%", sm: "1 1 160px" }, minWidth: 0 }} />
            ))}
          </Stack>
          <Skeleton variant="rounded" height={240} />
          <Skeleton variant="rounded" height={180} />
        </Stack>
      );
    }
    switch (section) {
      case "dashboard":
        return (
          <Stack spacing={3}>
            {(trunks.length === 0 || users.length === 0) && (
              <Card><CardContent>
                <Typography variant="h6" fontWeight={800}>Setup wizard</Typography>
                <Typography color="text.secondary" sx={{ mb: 1.5 }}>
                  1. Add a router / SBC / PC (Settings, copy command) · 2. Add a SIP trunk · 3. Add a gateway user · 4. Test by calling 000
                </Typography>
                <Stack direction="row" spacing={1} flexWrap="wrap" useFlexGap>
                  <Button variant="contained" onClick={() => copyText(relayCmdSh(serverIp, frpToken), "Router command")}>Copy router command</Button>
                  <Button variant="outlined" onClick={() => copyText(relayCmdPs(serverIp, frpToken), "Windows command")}>Copy Windows command</Button>
                </Stack>
              </CardContent></Card>
            )}
            <Card><CardContent>
              <Stack direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap>
                <Typography variant="h6" fontWeight={800}>Router / relay</Typography>
                <Chip color={router.connected ? "success" : "error"} label={router.connected ? "Router: Connected" : "Router: Offline"} />
              </Stack>
              <Typography color="text.secondary" sx={{ mt: 1 }}>
                Egress IP: <b>{router.egress_ip || balanceEgressIp || "unknown"}</b>
                {router.last_seen ? ` · Last seen: ${new Date(router.last_seen).toLocaleString()}` : " · Last seen: never"}
              </Typography>
            </CardContent></Card>
            <Stack direction="row" spacing={2} flexWrap="wrap" useFlexGap>
              {statCard("SIP trunks", trunks.length, `${registered} registered`, 0)}
              {statCard("Gateway users", users.length, `${users.filter((u) => u.registered_from).length} registered`, 1)}
              {statCard("Active calls", calls.length, "Refreshing every 2 seconds", 2)}
              {statCard("Paid minutes used", fmtDur(totalUsed), "Paid calls only · IVR and free numbers excluded", 3)}
            </Stack>
            <Card><CardContent>
              <Typography variant="h6" fontWeight={800}>Trunk health</Typography>
              <Box sx={{ overflowX: "auto", maxWidth: "100%", WebkitOverflowScrolling: "touch" }}>{trunkTable(false)}</Box>
            </CardContent></Card>
            <Card><CardContent>
              <Stack direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap>
                <Typography variant="h6" fontWeight={800} noWrap sx={{ minWidth: 0, flexShrink: 1, fontSize: { xs: "1.05rem", sm: "1.25rem" } }}>Live calls</Typography>
                {refreshIndicator}
              </Stack>
              <Box sx={{ overflowX: "auto", maxWidth: "100%", WebkitOverflowScrolling: "touch" }}>{callsTable()}</Box>
            </CardContent></Card>
          </Stack>
        );
      case "trunks":
        return (
          <Card><CardContent>
            <Stack direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap>
              <Box>
                <Typography variant="h6" fontWeight={800}>SIP trunks</Typography>
                <Typography color="text.secondary">Calls go out through a free trunk. Set the max simultaneous calls per SIP.</Typography>
              </Box>
              <Button variant="contained" startIcon={<AddIcon />} onClick={openAddTrunk}>Add trunk</Button>
            </Stack>
            <Box sx={{ overflowX: "auto", maxWidth: "100%", WebkitOverflowScrolling: "touch", mt: 1 }}>{trunkTable(true)}</Box>
          </CardContent></Card>
        );
      case "numbers":
        return (
          <Card><CardContent>
            <Typography variant="h6" fontWeight={800}>Numbers</Typography>
            <Typography color="text.secondary">Caller ID numbers (DIDs) from your SIP trunks. Inbound calls to a dedicated number ring its assigned users.</Typography>
            {isMobile ? (
              <Stack spacing={2} sx={{ mt: 2 }}>
                {trunks.map((t) => mobileCard(t.id, (
                  <Stack spacing={1}>
                    <Typography variant="h6" fontWeight={800} color="primary" sx={{ ...mono, wordBreak: "break-all", lineHeight: 1.25 }}>{t.sip_user}</Typography>
                    {labelValue("Host", <Typography fontWeight={700} sx={mono}>{t.sip_host}</Typography>)}
                    {labelValue("Country", <Typography fontWeight={700}>Bangladesh</Typography>)}
                    {labelValue("Assignment", <Typography fontWeight={700}>{t.assigned_to?.length ? t.assigned_to.join(", ") : "Shared pool"}</Typography>)}
                    {labelValue("Status", t.relay_offline
                      ? <Chip color="error" label="Relay offline" />
                      : <StatusChip ok={t.registered && t.enabled} label={t.registered && t.enabled ? "Active" : "Inactive"} />)}
                    <Button variant="outlined" size="large" fullWidth sx={{ mt: 1 }} onClick={() => setProfileId(t.id)}>View trunk profile</Button>
                  </Stack>
                )))}
                {trunks.length === 0 && <EmptyState text="No numbers yet. Add a trunk first." />}
              </Stack>
            ) : (
            <Stack divider={<Divider />}>
              {trunks.map((t) => (
                <Stack key={t.id} direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap sx={{ py: 1.5 }}>
                  <Box>
                    <Typography fontWeight={700} sx={mono}>{t.sip_user}</Typography>
                    <Typography variant="body2" color="text.secondary">
                      {t.sip_host} · Bangladesh
                      {t.assigned_to?.length ? ` · Assigned to ${t.assigned_to.join(", ")}` : " · Shared pool"}
                    </Typography>
                  </Box>
                  <Stack direction="row" spacing={0.5} flexWrap="wrap" useFlexGap>
                    {t.relay_offline
                      ? <Chip size="small" color="error" label="Relay offline" />
                      : <StatusChip ok={t.registered && t.enabled}
                          label={t.registered && t.enabled ? "Active" : "Inactive"} />}
                    <Chip size="small" color={t.assigned_to?.length ? "primary" : "default"} variant="outlined"
                      label={t.assigned_to?.length ? `Dedicated to ${t.assigned_to.join(", ")}` : "Shared pool"} />
                  </Stack>
                </Stack>
              ))}
              {trunks.length === 0 && <EmptyState text="No numbers yet. Add a trunk first." />}
            </Stack>
            )}
          </CardContent></Card>
        );
      case "users":
        return (
          <Card><CardContent>
            <Stack direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap>
              <Box>
                <Typography variant="h6" fontWeight={800}>Gateway users</Typography>
                <Typography color="text.secondary">Users sign in with these credentials in PortSIP / Groundwire. Caller ID is the trunk number.</Typography>
              </Box>
              <Button variant="contained" startIcon={<PersonAddIcon />} onClick={() => { setUerr(""); setUserDialog(true); }}>
                Add user
              </Button>
            </Stack>
            {userRows}
          </CardContent></Card>
        );
      case "calls":
        return (
          <Card><CardContent>
            <Stack direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap>
              <Typography variant="h6" fontWeight={800}>Live calls</Typography>
              {refreshIndicator}
            </Stack>
            <Box sx={{ overflowX: "auto", maxWidth: "100%", WebkitOverflowScrolling: "touch" }}>{callsTable()}</Box>
          </CardContent></Card>
        );
      case "history":
        return (
          <Card><CardContent>
            <Typography variant="h6" fontWeight={800}>Call history</Typography>
            <Typography color="text.secondary">Real duration for every call, including free calls.</Typography>
            <Stack direction="row" spacing={2} flexWrap="wrap" useFlexGap sx={{ my: 2 }}>
              <TextField size="small" label="Search history" value={histQuery}
                onChange={(e) => { setHistQuery(e.target.value); setHistPage(1); }}
                sx={{ flex: "1 1 220px" }}
                InputProps={{ startAdornment: <SearchIcon sx={{ mr: 1, color: "text.secondary" }} /> }} />
              <TextField size="small" select label="Direction" value={histDir}
                onChange={(e) => { setHistDir(e.target.value); setHistPage(1); }} sx={{ flex: { xs: "1 1 100%", sm: "0 1 200px" }, minWidth: { sm: 160 } }}>
                <MenuItem value="all">All directions</MenuItem>
                <MenuItem value="outbound">Outbound</MenuItem>
                <MenuItem value="inbound">Inbound</MenuItem>
              </TextField>
            </Stack>
            {isMobile ? (
              <Stack spacing={2}>
                {histRows.map((c, i) => mobileCard(String(i), (
                  <Stack spacing={1}>
                    <Stack direction="row" justifyContent="space-between" alignItems="center" spacing={1}>
                      <Typography variant="h6" fontWeight={800} sx={{ wordBreak: "break-all", lineHeight: 1.25 }}>{c.user}</Typography>
                      <Chip color="primary" label={fmtDur(c.duration_sec)} />
                    </Stack>
                    {labelValue("Callee", <Typography fontWeight={700} sx={{ ...mono, wordBreak: "break-all" }}>{c.dest}</Typography>)}
                    {labelValue("Direction", directionChip(c.direction))}
                    {labelValue("Trunk", <Typography fontWeight={700} sx={mono}>{c.trunk || "-"}</Typography>)}
                    {labelValue("Date", <Typography fontWeight={700}>{cdrWhen(c)}</Typography>)}
                    {labelValue("Duration", <Typography fontWeight={800} color="primary">{fmtDur(c.duration_sec)}</Typography>)}
                  </Stack>
                )))}
                {histRows.length === 0 && <EmptyState text={cdr.length ? "No calls match the current search or filter." : "No call history yet."} />}
              </Stack>
            ) : (
            <Box sx={{ overflowX: "auto", maxWidth: "100%", WebkitOverflowScrolling: "touch" }}>
              <Table size="small" aria-label="Call history" sx={{ minWidth: 620 }}>
                <TableHead>
                  <TableRow>
                    <TableCell>Date</TableCell><TableCell>Caller</TableCell><TableCell>Callee</TableCell>
                    <TableCell>Direction</TableCell><TableCell>Trunk</TableCell>
                    <TableCell align="right">Duration</TableCell>
                  </TableRow>
                </TableHead>
                <TableBody>
                  {histRows.map((c, i) => (
                    <TableRow key={i} hover>
                      <TableCell sx={{ whiteSpace: "nowrap" }}>{cdrWhen(c)}</TableCell>
                      <TableCell><Typography fontWeight={700}>{c.user}</Typography></TableCell>
                      <TableCell sx={mono}>{c.dest}</TableCell>
                      <TableCell>{directionChip(c.direction)}</TableCell>
                      <TableCell sx={mono}>{c.trunk || "-"}</TableCell>
                      <TableCell align="right"><Chip size="small" label={fmtDur(c.duration_sec)} /></TableCell>
                    </TableRow>
                  ))}
                  {histRows.length === 0 && (
                    <TableRow><TableCell colSpan={6}>
                      <EmptyState text={cdr.length ? "No calls match the current search or filter." : "No call history yet."} />
                    </TableCell></TableRow>
                  )}
                </TableBody>
              </Table>
            </Box>
            )}
            {histPages > 1 && (
              <Stack alignItems="center" sx={{ mt: 2 }}>
                <Pagination count={histPages} page={histPageSafe} color="primary"
                  size={isMobile ? "small" : "medium"} siblingCount={isMobile ? 0 : 1} boundaryCount={1}
                  onChange={(_, p) => setHistPage(p)} aria-label="Call history pages" />
              </Stack>
            )}
          </CardContent></Card>
        );
      case "routing":
        return (
          <Card><CardContent>
            <Typography variant="h6" fontWeight={800}>Call routing</Typography>
            <Typography color="text.secondary" sx={{ mb: 2 }}>
              A dedicated trunk can be assigned to a group of users. Group members always call through
              that assigned SIP number, and shared pool users never use it. Inbound calls to a dedicated
              number ring all registered group members at once; the first to answer wins. Shared pool
              users use the least-loaded free shared trunk. If a dedicated trunk is busy or the relay is
              offline, the call fails with Service Unavailable unless fallback to the shared pool is
              enabled for that user.
            </Typography>
            <Stack spacing={1.5}>
              {[
                "Incoming gateway call",
                "Check blocked/allowed prefixes plus minute, concurrent and per-call limits",
                "Use the user's dedicated trunk, or pick the least-loaded shared trunk",
                "Bridge voice both ways through the BD relay",
              ].map((step, i) => (
                <Stack key={step} direction="row" spacing={2} alignItems="center">
                  <Box sx={{ width: 32, height: 32, flexShrink: 0, borderRadius: "50%", bgcolor: "primary.main", color: "#fff", display: "grid", placeItems: "center", fontWeight: 800 }}>{i + 1}</Box>
                  <Typography fontWeight={600}>{step}</Typography>
                </Stack>
              ))}
            </Stack>
          </CardContent></Card>
        );
      case "analytics":
        return (
          <Card><CardContent>
            <Stack direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap spacing={2}>
              <Box>
                <Typography variant="h6" fontWeight={800}>Analytics</Typography>
                <Typography color="text.secondary">Paid call duration per {analyticsRange === "daily" ? "day" : "week"} — IVR and free numbers excluded.</Typography>
              </Box>
              <Stack direction="row" spacing={1.5} alignItems="center" flexWrap="wrap" useFlexGap>
                <ToggleButtonGroup size="small" exclusive value={analyticsRange}
                  onChange={(_, v) => v && setAnalyticsRange(v)} aria-label="Analytics range">
                  <ToggleButton value="daily">Daily</ToggleButton>
                  <ToggleButton value="weekly">Weekly</ToggleButton>
                </ToggleButtonGroup>
                <Button variant="outlined" startIcon={<DownloadIcon />} onClick={exportCsv} disabled={cdr.length === 0}>
                  Export CSV
                </Button>
              </Stack>
            </Stack>
            {analyticsData.length === 0 ? (
              <EmptyState text="No paid calls yet. Analytics will appear after the first paid call." />
            ) : (
              <Box sx={{ mt: 3, display: "flex", alignItems: "flex-end", gap: 1.5, height: 220, overflowX: "auto", pb: 1 }}
                role="img" aria-label={`Bar chart of call duration, ${analyticsRange}`}>
                {analyticsData.map((d) => (
                  <Box key={d.label} sx={{ flex: "1 0 56px", display: "flex", flexDirection: "column", alignItems: "center", gap: 0.75, height: "100%", justifyContent: "flex-end" }}>
                    <Typography variant="caption" fontWeight={700}>{fmtDur(d.seconds)}</Typography>
                    <Tooltip title={`${d.label}: ${fmtDur(d.seconds)} across ${d.calls} call${d.calls === 1 ? "" : "s"}`}>
                      <Box sx={{
                        width: "100%", maxWidth: 56, borderRadius: "8px 8px 0 0", bgcolor: "primary.main",
                        height: `${Math.max(3, (d.seconds / analyticsMax) * 72)}%`,
                        transition: "height .3s ease",
                      }} />
                    </Tooltip>
                    <Typography variant="caption" color="text.secondary" sx={{ textAlign: "center", wordBreak: "break-word" }}>
                      {d.label}
                    </Typography>
                  </Box>
                ))}
              </Box>
            )}
          </CardContent></Card>
        );
      case "logs":
        return (
          <Card><CardContent>
            <Stack direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap>
              <Box>
                <Typography variant="h6" fontWeight={800}>Logs</Typography>
                <Typography color="text.secondary">Engine log stream. Newest at the bottom.</Typography>
              </Box>
              <Button variant="outlined" startIcon={logsPaused ? <PlayArrowIcon /> : <PauseIcon />}
                onClick={() => setLogsPaused((v) => !v)} aria-pressed={logsPaused}>
                {logsPaused ? "Resume" : "Pause"}
              </Button>
            </Stack>
            <Box ref={logBoxRef} tabIndex={0} aria-label="Engine log"
              sx={{ mt: 2, p: { xs: 1.5, sm: 2 }, borderRadius: 3, bgcolor: "#171013", maxHeight: { xs: "60dvh", sm: 520 }, overflowY: "auto", overflowX: "hidden",
                ...mono, fontSize: 12, lineHeight: 1.7 }}>
              {logs.length === 0
                ? <Typography sx={{ color: "#E8DDE2", ...mono, fontSize: 12 }}>No log lines yet.</Typography>
                : logs.map((line, i) => (
                    <Box key={i} sx={{ color: logColor(line), whiteSpace: "pre-wrap", wordBreak: "break-all" }}>{fmtLogLine(line)}</Box>
                  ))}
            </Box>
          </CardContent></Card>
        );
      case "settings":
        return (
          <Stack spacing={3}>
            <Card><CardContent>
              <Typography variant="h6" fontWeight={800}>Settings</Typography>
              <Typography fontWeight={700} sx={{ mt: 2 }}>Theme</Typography>
              <Typography variant="body2" color="text.secondary">System follows your device. Remembered on this device.</Typography>
              <RadioGroup row value={themeMode} onChange={(e) => setMode(e.target.value as ThemeMode)} aria-label="Theme">
                <FormControlLabel value="system" control={<Radio />} label="System" />
                <FormControlLabel value="light" control={<Radio />} label="Light" />
                <FormControlLabel value="dark" control={<Radio />} label="Dark" />
              </RadioGroup>
            </CardContent></Card>
            <Card><CardContent>
              <Typography variant="h6" fontWeight={800}>Provider host</Typography>
              <Typography color="text.secondary" sx={{ mb: 2 }}>
                Default SIP provider host for new trunks. Existing trunks keep their own provider host.
              </Typography>
              <Stack direction="row" spacing={1.5} alignItems="center" flexWrap="wrap" useFlexGap>
                <TextField label="Provider SIP host" value={providerHost}
                  onChange={(e) => { providerHostDirty.current = true; setProviderHost(e.target.value); }}
                  placeholder="sip.your-provider.com" sx={{ flex: 1, minWidth: 220 }} />
                <Button variant="contained" onClick={async () => {
                  const r = await api("/api/settings", { method: "POST", body: JSON.stringify({ provider_host: providerHost.trim() }) });
                  if (r.data.ok) {
                    providerHostDirty.current = false;
                    if (r.data.provider_host !== undefined) setProviderHost(r.data.provider_host || "");
                    setToast("Provider host saved");
                  } else {
                    setToast(r.data.error || "Could not save provider host");
                  }
                }}>Save provider</Button>
              </Stack>
            </CardContent></Card>
            <Card><CardContent>
              <Typography variant="h6" fontWeight={800}>Gateway server</Typography>
              <Typography color="text.secondary" sx={{ mb: 2 }}>
                Point PortSIP / Groundwire to this server with a gateway user account.
              </Typography>
              <Stack spacing={1.5}>
                {[
                  { label: "Server", value: gatewayHost || serverIp || "Not set on server (GW_PUBLIC_HOST)" },
                  { label: "Transport", value: "UDP" },
                  { label: "Port", value: "Not required (5060 default)" },
                ].map((row) => (
                  <Stack key={row.label} direction="row" justifyContent="space-between" alignItems="center" spacing={1} sx={{ minWidth: 0 }}>
                    <Box>
                      <Typography variant="body2" color="text.secondary">{row.label}</Typography>
                      <Typography fontWeight={700} sx={mono}>{row.value}</Typography>
                    </Box>
                    <Tooltip title={`Copy ${row.label.toLowerCase()}`}>
                      <IconButton aria-label={`Copy ${row.label}`} onClick={() => copyText(row.value, row.label)}>
                        <ContentCopyIcon />
                      </IconButton>
                    </Tooltip>
                  </Stack>
                ))}
              </Stack>
            </CardContent></Card>
            <Card><CardContent>
              <Stack direction="row" justifyContent="space-between" alignItems="center" flexWrap="wrap" useFlexGap>
                <Typography variant="h6" fontWeight={800}>Router / relay</Typography>
                <Chip color={router.connected ? "success" : "error"} label={router.connected ? "Router: Connected" : "Router: Offline"} />
              </Stack>
              <Typography color="text.secondary" sx={{ mt: 1 }}>
                Egress IP: <b>{router.egress_ip || balanceEgressIp || "unknown"}</b>
                {router.last_seen ? ` · Last seen: ${new Date(router.last_seen).toLocaleString()}` : " · Last seen: never"}
              </Typography>
            </CardContent></Card>
            <Card><CardContent>
              <Typography variant="h6" fontWeight={800}>Add router / SBC / PC</Typography>
              <Typography color="text.secondary" sx={{ mb: 2 }}>
                Run one command on the device in the trunk country (OpenWrt, Linux, macOS, Raspberry Pi, or Windows PC). It links back to this server automatically.
              </Typography>
              <Stack spacing={2}>
                {[
                  { label: "Router / Linux / macOS / Raspberry Pi", value: relayCmdSh(serverIp, frpToken) },
                  { label: "Windows PC (PowerShell)", value: relayCmdPs(serverIp, frpToken) },
                ].map((row) => (
                  <Box key={row.label}>
                    <Typography variant="body2" color="text.secondary">{row.label}</Typography>
                    <Stack direction="row" alignItems="center" spacing={1}>
                      <Typography sx={{ ...mono, wordBreak: "break-all", flex: 1 }}>{row.value}</Typography>
                      <Tooltip title="Copy command">
                        <IconButton aria-label={`Copy ${row.label} command`} onClick={() => copyText(row.value, row.label)}>
                          <ContentCopyIcon />
                        </IconButton>
                      </Tooltip>
                    </Stack>
                  </Box>
                ))}
              </Stack>
            </CardContent></Card>
            <Card><CardContent>
              <Typography variant="h6" fontWeight={800}>Admin account</Typography>
              <Typography color="text.secondary" sx={{ mb: 2 }}>
                Signed in as <b>{adminUser}</b>. Changing credentials signs you out everywhere.
              </Typography>
              <Stack spacing={2}>
                <TextField fullWidth label="Current password" type="password" value={curPw}
                  onChange={(e) => setCurPw(e.target.value)} autoComplete="current-password" />
                <TextField fullWidth label="Username" value={newUser}
                  onChange={(e) => setNewUser(e.target.value)} autoComplete="username"
                  helperText="3-32 characters: a-z 0-9 _ . -" />
                <TextField fullWidth label="New password (leave blank to keep)" type="password" value={newPw}
                  onChange={(e) => setNewPw(e.target.value)} autoComplete="new-password"
                  helperText="At least 8 characters" />
                <TextField fullWidth label="Confirm new password" type="password" value={confirmPw}
                  onChange={(e) => setConfirmPw(e.target.value)} autoComplete="new-password" />
                {credErr && <Alert severity="error">{credErr}</Alert>}
                <Button variant="contained" sx={{ alignSelf: { xs: "stretch", sm: "flex-start" } }} onClick={async () => {
                  setCredErr("");
                  const r = await api("/api/admin/change", { method: "POST", body: JSON.stringify({
                    current_password: curPw, new_username: newUser,
                    new_password: newPw, confirm_password: confirmPw }) });
                  if (r.data.ok) {
                    setToast("Credentials changed. Sign in again.");
                    setCurPw(""); setNewPw(""); setConfirmPw(""); setPw("");
                    setLoginUser(r.data.username || newUser);
                    setLogged(false);
                  } else setCredErr(r.data.error || "Could not change credentials");
                }}>Change credentials</Button>
              </Stack>
            </CardContent></Card>
            <Card><CardContent>
              <Typography variant="h6" fontWeight={800}>IVR dial codes</Typography>
              <Typography color="text.secondary">Free for gateway users. No minutes are deducted.</Typography>
              <Stack divider={<Divider />} sx={{ mt: 1 }}>
                {[
                  { code: balanceCode, text: "Menu: 1 balance, 2 remaining minutes, 3 trunk status, 4 last call, 0 repeat, # exit" },
                  { code: "001", text: "Remaining minutes" },
                  { code: "002", text: "Trunk number and registration status" },
                  { code: "003", text: "Last call duration" },
                ].map((row) => (
                  <Stack key={row.code + row.text} direction="row" spacing={2} alignItems="center" sx={{ py: 1.25 }}>
                    <Chip label={row.code} color="primary" variant="outlined" sx={{ ...mono, minWidth: 64 }} />
                    <Typography>{row.text}</Typography>
                  </Stack>
                ))}
              </Stack>
              <Stack direction="row" spacing={1.5} sx={{ mt: 2 }} alignItems="center" flexWrap="wrap" useFlexGap>
                <TextField size="small" label="Balance menu code" value={balanceCode}
                  onChange={(e) => setBalanceCode(e.target.value)} sx={{ width: { xs: "100%", sm: 180 } }}
                  inputProps={{ inputMode: "numeric", "aria-label": "Balance menu code" }} />
                <Button variant="contained" onClick={async () => {
                  const r = await api("/api/settings", { method: "POST", body: JSON.stringify({ balance_code: balanceCode }) });
                  setToast(r.data.ok ? "Balance code saved" : r.data.error || "Could not save");
                  refresh();
                }}>Save code</Button>
              </Stack>
            </CardContent></Card>
          </Stack>
        );
    }
  };

  return (
    <ThemeProvider theme={theme}>
      <CssBaseline />
      {!logged ? (
        <Box sx={{ minHeight: "100vh", display: "grid", placeItems: "center", p: 2, bgcolor: "background.default" }}>
          <Card sx={{ width: "100%", maxWidth: 420, animation: "loginIn .4s ease both",
            "@keyframes loginIn": { from: { opacity: 0, transform: "translateY(16px) scale(.98)" }, to: { opacity: 1, transform: "none" } } }}>
            <CardContent sx={{ p: { xs: 2.5, sm: 4 } }}>
              <Stack direction="row" spacing={1.5} alignItems="center" sx={{ mb: 2 }}>
                <Box sx={{ width: 42, height: 42, borderRadius: 2.5, bgcolor: "primary.main", color: "#fff", display: "grid", placeItems: "center" }}>
                  <RouterIcon />
                </Box>
                <Box>
                  <Typography variant="h6" fontWeight={800} lineHeight={1.15}>SIP Admin Panel</Typography>
                  <Typography variant="body2" color="text.secondary">Sign in to manage your gateway</Typography>
                </Box>
              </Stack>
              <LoginCritter look={(loginUser.length - 6) * 0.9}
                covering={loginFocus === "pass"} peeking={showPw} />
              <Stack spacing={2}>
                <TextField fullWidth label="Username" value={loginUser} autoFocus
                  onChange={(e) => setLoginUser(e.target.value)} autoComplete="username"
                  onFocus={() => setLoginFocus("user")} onBlur={() => setLoginFocus(null)}
                  onKeyDown={(e) => e.key === "Enter" && login()} />
                <TextField fullWidth type={showPw ? "text" : "password"} label="Password" value={pw}
                  onChange={(e) => setPw(e.target.value)} autoComplete="current-password"
                  onFocus={() => setLoginFocus("pass")} onBlur={() => setLoginFocus(null)}
                  onKeyDown={(e) => e.key === "Enter" && login()}
                  InputProps={{ endAdornment: (
                    <InputAdornment position="end">
                      <IconButton edge="end" tabIndex={-1}
                        aria-label={showPw ? "Hide password" : "Show password"}
                        aria-pressed={showPw}
                        onMouseDown={(e) => e.preventDefault()}
                        onClick={() => setShowPw(!showPw)}>
                        {showPw ? <VisibilityOffIcon /> : <VisibilityIcon />}
                      </IconButton>
                    </InputAdornment>) }} />
              </Stack>
              {lerr && <Alert severity="error" sx={{ mt: 2 }}>{lerr}</Alert>}
              <Button fullWidth variant="contained" size="large" sx={{ mt: 2.5 }} onClick={login}>Login</Button>
              <Stack direction="row" justifyContent="center" sx={{ mt: 2 }}>
                <Tooltip title={isDark ? "Light theme" : "Dark theme"}>
                  <IconButton aria-label="Toggle theme" onClick={() => setMode(isDark ? "light" : "dark")}>
                    {isDark ? <LightModeIcon /> : <DarkModeIcon />}
                  </IconButton>
                </Tooltip>
              </Stack>
            </CardContent>
          </Card>
        </Box>
      ) : (
        <Box sx={{ display: "flex", minHeight: "100vh", bgcolor: "background.default" }}>
          <Box sx={{ display: { xs: "none", md: "block" }, width: 240, flexShrink: 0,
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
              <Toolbar sx={{ gap: { xs: 0.5, sm: 1.5 }, px: { xs: 1, sm: 2 }, minHeight: 60 }}>
                <IconButton sx={{ display: { md: "none" } }} aria-label="Open menu" onClick={() => setDrawer(true)}>
                  <MenuIcon />
                </IconButton>
                <Typography variant="h6" fontWeight={800}>
                  {NAV.find((n) => n.id === section)?.label}
                </Typography>
                <Chip size="small" label="Production" color="primary" variant="outlined"
                  sx={{ display: { xs: "none", sm: "inline-flex" } }} />
                <Box sx={{ flexGrow: 1 }} />
                <Button variant="outlined" color="inherit" startIcon={<SearchIcon />}
                  onClick={() => { setPaletteQuery(""); setPaletteIndex(0); setPaletteOpen(true); }}
                  aria-label="Open command palette"
                  sx={{ borderColor: "divider", color: "text.secondary", minWidth: { xs: 44, sm: 220 }, width: { xs: 44, sm: "auto" }, px: { xs: 0, sm: 2 }, justifyContent: { xs: "center", sm: "flex-start" }, "& .MuiButton-startIcon": { margin: { xs: 0, sm: undefined } } }}>
                  <Box component="span" sx={{ display: { xs: "none", sm: "inline" } }}>
                    Search sections, trunks, users… Ctrl+K
                  </Box>
                </Button>
                <TextField size="small" label="Filter" placeholder="Filter lists" value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  sx={{ width: { xs: 110, sm: 160 }, display: { xs: "none", lg: "block" } }} />
                <Tooltip title="Notifications">
                  <IconButton aria-label={`Notifications, ${alerts.length} alerts`}
                    onClick={(e) => setBellAnchor(e.currentTarget)}>
                    <Badge badgeContent={alerts.length} color="error">
                      <NotificationsIcon />
                    </Badge>
                  </IconButton>
                </Tooltip>
                <Menu anchorEl={bellAnchor} open={!!bellAnchor} onClose={() => setBellAnchor(null)}>
                  {alerts.map((t) => (
                    <MenuItem key={t.id} onClick={() => { setSection("trunks"); setBellAnchor(null); }}>
                      Trunk {t.sip_user} {t.relay_offline
                        ? "relay is offline. Users get Service Unavailable."
                        : "is not registered."}
                    </MenuItem>
                  ))}
                  {alerts.length === 0 && (
                    <MenuItem onClick={() => setBellAnchor(null)}>All trunks healthy</MenuItem>
                  )}
                </Menu>
                <Tooltip title={isDark ? "Light theme" : "Dark theme"}>
                  <IconButton aria-label="Toggle theme" onClick={() => setMode(isDark ? "light" : "dark")}>
                    {isDark ? <LightModeIcon /> : <DarkModeIcon />}
                  </IconButton>
                </Tooltip>
              </Toolbar>
            </AppBar>
            <Container maxWidth="lg" sx={{ py: { xs: 2, sm: 3 }, px: { xs: 1.5, sm: 3 }, pb: { xs: 13, md: 3 }, width: "100%" }}>
              {!online && loaded && (
                <Alert severity="warning" sx={{ mb: 2 }}
                  action={<Button color="inherit" onClick={refresh}>Retry</Button>}>
                  Reconnecting. Showing the last data received.
                </Alert>
              )}
              <Box key={section} sx={{
                animation: "fadeSlide .24s ease both",
                "@keyframes fadeSlide": {
                  from: { opacity: 0, transform: "translateY(10px)" },
                  to: { opacity: 1, transform: "none" },
                },
              }}>
                {sectionBody()}
              </Box>
            </Container>

            {/* mobile bottom navigation */}
            <Paper elevation={0} sx={{ display: { xs: "block", md: "none" }, position: "fixed",
              left: 0, right: 0, bottom: 0, zIndex: 1200, borderTop: "1px solid", borderColor: "divider",
              bgcolor: "background.paper", pb: "env(safe-area-inset-bottom)" }}>
              <BottomNavigation showLabels
                value={["dashboard", "trunks", "users", "calls"].includes(section) ? section : "more"}
                onChange={(_, v) => { if (v === "more") setDrawer(true); else { setSection(v as Section); setDrawer(false); } }}
                sx={{ height: 68, bgcolor: "transparent",
                  "& .MuiBottomNavigationAction-root": { minWidth: 0, py: 1, color: "text.secondary" },
                  "& .Mui-selected": { color: "primary.main" },
                  "& .MuiBottomNavigationAction-label": { fontSize: 12, fontWeight: 700, mt: 0.25 } }}>
                <BottomNavigationAction label="Dashboard" value="dashboard" icon={<DashboardIcon />} />
                <BottomNavigationAction label="Trunks" value="trunks" icon={<RouterIcon />} />
                <BottomNavigationAction label="Users" value="users" icon={<PeopleIcon />} />
                <BottomNavigationAction label="Calls" value="calls"
                  icon={<Badge badgeContent={calls.length} color="success"><CallIcon /></Badge>} />
                <BottomNavigationAction label="More" value="more" icon={<MoreHorizIcon />} />
              </BottomNavigation>
            </Paper>
          </Box>
        </Box>
      )}

      {/* command palette */}
      <Dialog open={paletteOpen} onClose={() => setPaletteOpen(false)} fullWidth maxWidth="sm"
        aria-label="Command palette">
        <DialogContent sx={{ p: 2 }}>
          <TextField fullWidth autoFocus label="Search sections, trunks, users"
            value={paletteQuery}
            onChange={(e) => { setPaletteQuery(e.target.value); setPaletteIndex(0); }}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") {
                e.preventDefault();
                setPaletteIndex((i) => Math.min(paletteItems.length - 1, i + 1));
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setPaletteIndex((i) => Math.max(0, i - 1));
              } else if (e.key === "Enter" && paletteItems[paletteIndex]) {
                paletteItems[paletteIndex].action();
                setPaletteOpen(false);
              }
            }}
            InputProps={{ startAdornment: <SearchIcon sx={{ mr: 1, color: "text.secondary" }} /> }} />
          <List sx={{ mt: 1, maxHeight: 360, overflowY: "auto" }} role="listbox" aria-label="Results">
            {paletteItems.map((item, i) => (
              <ListItemButton key={`${item.hint}-${item.label}`} selected={i === paletteIndex}
                role="option" aria-selected={i === paletteIndex}
                onMouseEnter={() => setPaletteIndex(i)}
                onClick={() => { item.action(); setPaletteOpen(false); }}
                sx={{ borderRadius: 3 }}>
                <ListItemText primary={item.label} secondary={item.hint} />
              </ListItemButton>
            ))}
            {paletteItems.length === 0 && <EmptyState text="No matches." />}
          </List>
          <Typography variant="caption" color="text.secondary">
            Arrow keys to move, Enter to open, Esc to close.
          </Typography>
        </DialogContent>
      </Dialog>

      {/* trunk add / edit */}
      <Dialog open={!!trunkDialog} onClose={() => setTrunkDialog(null)} fullWidth maxWidth="sm">
        <DialogTitle>{trunkDialog?.mode === "edit" ? `Edit trunk ${tName}` : "Add SIP trunk"}</DialogTitle>
        <DialogContent>
          <Stack spacing={2.5} sx={{ mt: 1 }}>
            <TextField fullWidth label="Name (SIP number)" value={tuser}
              onChange={(e) => { setTuser(e.target.value); setTName(e.target.value); }} />
            <TextField fullWidth label="Provider SIP host" value={thost} onChange={(e) => setThost(e.target.value)} placeholder="sip.your-provider.com" helperText="Your provider host from Settings or enter it here. Example hosts are rejected." />
            <TextField fullWidth label={trunkDialog?.mode === "edit" ? "SIP password (blank = keep current)" : "SIP password"}
              type={showTpass ? "text" : "password"} value={tpass} onChange={(e) => setTpass(e.target.value)} />
            {trunkDialog?.mode === "edit" && (
              <Stack direction="row" spacing={1}>
                <Button size="small" variant="outlined" onClick={async () => {
                  const r = await api(`/api/trunks/${trunkDialog.trunk.id}/reveal-pass`, { method: "POST" });
                  if (r.data.ok) { setTpass(r.data.sip_pass || ""); setShowTpass(true); }
                  else setTerr(r.data.error || "Could not reveal password");
                }}>Reveal password</Button>
                <Button size="small" variant="outlined" disabled={!tpass} onClick={() => copyText(tpass, "SIP password")}>Copy password</Button>
              </Stack>
            )}
            <TextField fullWidth label="Max simultaneous calls" type="number" value={tmax}
              onChange={(e) => setTmax(parseInt(e.target.value) || 1)} inputProps={{ min: 1, max: 100 }} />
            <Stack direction="row" justifyContent="space-between" alignItems="center">
              <Typography fontWeight={700}>Enabled</Typography>
              <Switch checked={tenabled} inputProps={{ "aria-label": "Trunk enabled" }}
                onChange={(e) => setTenabled(e.target.checked)} />
            </Stack>
            {trunkDialog?.mode === "add" && (
              <>
                <Divider />
                <Typography fontWeight={700}>Provider balance API (optional)</Typography>
                <TextField fullWidth label="Provider portal API username" value={tapiuser}
                  onChange={(e) => setTapiuser(e.target.value)} />
                <TextField fullWidth label="Provider portal API password" type="password" value={tapipass}
                  onChange={(e) => setTapipass(e.target.value)} />
                <TextField fullWidth label="Provider API base URL" value={tapiBase}
                  onChange={(e) => setTapiBase(e.target.value)} placeholder="https://your-provider.com"
                  helperText="Balance login goes to this base via the relay." />
              </>
            )}
            {terr && <Alert severity="error">{terr}</Alert>}
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setTrunkDialog(null)}>Cancel</Button>
          <Button variant="contained" onClick={saveTrunk}>
            {trunkDialog?.mode === "edit" ? "Save trunk" : "Add trunk"}
          </Button>
        </DialogActions>
      </Dialog>

      {/* balance API credentials */}
      <Dialog open={!!apiDialog} onClose={() => setApiDialog(null)} fullWidth maxWidth="sm">
        <DialogTitle>Provider balance API for {apiDialog?.sip_user}</DialogTitle>
        <DialogContent>
          <Stack spacing={2.5} sx={{ mt: 1 }}>
            <Typography color="text.secondary">
              Portal credentials used by the balance IVR. Requests go through the router BD IP only.
              Leave the username empty to remove the credentials.
            </Typography>
            <TextField fullWidth label="Provider portal API username" value={auser}
              onChange={(e) => setAuser(e.target.value)} autoFocus />
            <TextField fullWidth label="Provider portal API password (blank = keep current)" type="password"
              value={apass} onChange={(e) => setApass(e.target.value)} />
            <TextField fullWidth label="Provider API base URL" value={aapiBase}
              onChange={(e) => setAapiBase(e.target.value)} placeholder="https://your-provider.com"
              helperText="Balance login goes to this base via the relay. Wrong base causes login 502." />
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setApiDialog(null)}>Cancel</Button>
          <Button variant="contained" onClick={saveApi}>Save API credentials</Button>
        </DialogActions>
      </Dialog>

      {/* add user */}
      <Dialog open={userDialog} onClose={() => setUserDialog(false)} fullWidth maxWidth="sm">
        <DialogTitle>Add gateway user</DialogTitle>
        <DialogContent>
          <Stack spacing={2.5} sx={{ mt: 1 }}>
            <TextField fullWidth label="Username" value={uname} autoFocus
              onChange={(e) => setUname(e.target.value)} />
            <TextField fullWidth label="Password (min 6 characters)" type="password" value={upass}
              onChange={(e) => setUpass(e.target.value)} />
            <TextField fullWidth label="Minute limit (0 = unlimited)" type="number" value={umaxmin}
              onChange={(e) => setUmaxmin(parseInt(e.target.value) || 0)} inputProps={{ min: 0 }} />
            <TextField fullWidth label="Max simultaneous calls (0 = unlimited)" type="number" value={umaxconc}
              onChange={(e) => setUmaxconc(parseInt(e.target.value) || 0)} inputProps={{ min: 0 }} />
            {userSettingsFields(uassigned, setUassigned, ufallback, setUfallback, umaxcall, setUmaxcall, ublocked, setUblocked, uallowed, setUallowed)}
            {uerr && <Alert severity="error">{uerr}</Alert>}
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setUserDialog(false)}>Cancel</Button>
          <Button variant="contained" startIcon={<PersonAddIcon />} onClick={addUser}>Create user</Button>
        </DialogActions>
      </Dialog>

      {/* user limits */}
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

      {/* trunk profile */}
      {(() => {
        const t = trunks.find((x) => x.id === profileId);
        if (!t) return null;
        const mine = cdr.filter((c) => c.trunk === t.sip_user);
        const paid = mine.filter((c) => isPaidCdr(c, balanceCode));
        const today = new Date().toLocaleDateString("en-CA");
        const paidToday = paid.filter((c) => cdrLocalDate(c) === today);
        const mins = (rows: Cdr[]) => (rows.reduce((a, c) => a + (c.duration_sec || 0), 0) / 60).toFixed(1);
        const live = calls.filter((c) => c.trunk === t.sip_user);
        const row = (label: string, value: React.ReactNode) => (
          <Stack direction="row" justifyContent="space-between" alignItems="center" spacing={2} sx={{ py: 0.75 }}>
            <Typography variant="body2" color="text.secondary">{label}</Typography>
            <Box sx={{ textAlign: "right" }}>{value}</Box>
          </Stack>
        );
        return (
          <Dialog open onClose={() => setProfileId(null)} fullWidth maxWidth="sm" scroll="paper" aria-label="Trunk profile">
            <DialogTitle sx={{ pb: 0 }}>
              <Stack direction="row" spacing={1.5} alignItems="center">
                <AccountCircleIcon color="primary" sx={{ fontSize: 40 }} />
                <Box sx={{ minWidth: 0 }}>
                  <Typography variant="h6" fontWeight={800} sx={{ ...mono, wordBreak: "break-all" }}>
                    {t.sip_user}
                  </Typography>
                  <Typography variant="body2" color="text.secondary" sx={mono}>{t.sip_host}</Typography>
                </Box>
              </Stack>
            </DialogTitle>
            <DialogContent>
              <Stack spacing={2} sx={{ mt: 1 }}>
                {trunkChips(t)}
                <Box>
                  {row("Status", t.relay_offline
                    ? <Chip size="small" color="error" label="Relay offline — users get Service Unavailable" />
                    : <StatusChip ok={t.registered} label={!t.enabled ? "Disabled" : t.registered ? "Registered" : "Registering"} />)}
                  {row("Channels", <Typography fontWeight={700}>{t.active} / {t.max_calls} in use</Typography>)}
                  <LinearProgress variant="determinate" aria-label="Channel usage"
                    value={Math.min(100, (t.active / Math.max(1, t.max_calls)) * 100)}
                    sx={{ height: 8, borderRadius: 99 }} />
                  {row("Assignment", <Typography fontWeight={700}>
                    {t.assigned_to?.length ? `Dedicated to ${t.assigned_to.join(", ")}` : "Shared pool"}</Typography>)}
                  {row("Balance API", <Typography fontWeight={700}>
                    {t.has_api_pass ? `Set${t.api_user ? ` (${t.api_user})` : ""}` : "Not set"}</Typography>)}
                  {row("Enabled", (
                    <Switch checked={t.enabled} inputProps={{ "aria-label": "Toggle trunk" }}
                      onChange={async () => { await api(`/api/trunks/${t.id}/toggle`, { method: "POST" }); refresh(); }} />
                  ))}
                </Box>
                <Divider />
                <Box>
                  <Typography variant="overline" color="text.secondary" fontWeight={700}>Balance</Typography>
                  {balanceCell(t)}
                </Box>
                <Divider />
                <Box>
                  <Typography variant="overline" color="text.secondary" fontWeight={700}>Usage (paid calls only)</Typography>
                  {row("Today", <Typography fontWeight={700}>{mins(paidToday)} min · {paidToday.length} calls</Typography>)}
                  {row("Total recorded", <Typography fontWeight={700}>{mins(paid)} min · {paid.length} calls</Typography>)}
                  {row("All calls recorded", <Typography fontWeight={700}>{mine.length}</Typography>)}
                  {live.length > 0 && row("Live now", <Typography fontWeight={700} color="primary">
                    {live.map((c) => `${c.user} → ${c.dest}`).join(", ")}</Typography>)}
                </Box>
                <Divider />
                <Box>
                  <Typography variant="overline" color="text.secondary" fontWeight={700}>Recent calls on this trunk</Typography>
                  {mine.length === 0
                    ? <EmptyState text="No calls recorded on this trunk yet." />
                    : (
                      <Box sx={{ overflowX: "auto", maxWidth: "100%", WebkitOverflowScrolling: "touch" }}>
                      <Table size="small" aria-label="Recent trunk calls" sx={{ minWidth: 340 }}>
                        <TableBody>
                          {mine.slice(0, 8).map((c, i) => (
                            <TableRow key={i}>
                              <TableCell>
                                <Typography variant="body2" fontWeight={700}>{c.user} → {c.dest}</Typography>
                                <Typography variant="caption" color="text.secondary">{cdrWhen(c)}</Typography>
                              </TableCell>
                              <TableCell>{directionChip(c.direction)}</TableCell>
                              <TableCell align="right">{fmtDur(c.duration_sec)}</TableCell>
                            </TableRow>
                          ))}
                        </TableBody>
                      </Table>
                      </Box>
                    )}
                </Box>
              </Stack>
            </DialogContent>
            <DialogActions sx={{ flexWrap: "wrap" }}>
              <Button color="error" startIcon={<DeleteIcon />} onClick={() => {
                setProfileId(null);
                setConfirmDel({ kind: "trunk", id: t.id, label: `${t.sip_user}@${t.sip_host}` });
              }}>Delete</Button>
              <Button startIcon={<KeyIcon />} onClick={() => {
                setAuser(t.api_user || ""); setApass(""); setAapiBase(t.api_base || (t.sip_host ? `https://${t.sip_host}` : "")); setApiDialog(t);
              }}>API</Button>
              <Button startIcon={<EditIcon />} onClick={() => openEditTrunk(t)}>Edit</Button>
              <Button variant="contained" onClick={() => setProfileId(null)}>Close</Button>
            </DialogActions>
          </Dialog>
        );
      })()}

      {/* delete confirm */}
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
        anchorOrigin={{ vertical: "bottom", horizontal: isMobile ? "center" : "right" }}
        sx={{ maxWidth: "calc(100vw - 24px)", bottom: { xs: 84, md: 24 } }} />
    </ThemeProvider>
  );
}
