import { createTheme } from "@mui/material/styles";

// Material 3, soft — After Class pink, flat, no gradients.
export const theme = createTheme({
  palette: {
    mode: "light",
    primary: { main: "#D9345E", light: "#F27A93", dark: "#B01E44", contrastText: "#fff" },
    secondary: { main: "#F7A8B8", contrastText: "#5B1F2E" },
    background: { default: "#F7F3F5", paper: "#FFFFFF" },
    text: { primary: "#2B1A1E", secondary: "#7A5A60" },
    success: { main: "#2E7D32" },
    error: { main: "#C62828" },
  },
  shape: { borderRadius: 20 },
  typography: {
    fontFamily: "'Segoe UI', system-ui, -apple-system, Roboto, sans-serif",
    h5: { fontWeight: 700 },
    h6: { fontWeight: 700 },
    button: { textTransform: "none", fontWeight: 700 },
  },
  components: {
    MuiCard: {
      styleOverrides: {
        root: {
          borderRadius: 16,
          boxShadow: "0 2px 12px rgba(43, 18, 32, 0.08)",
          border: "1px solid #EDE3E7",
        },
      },
    },
    MuiButton: {
      styleOverrides: {
        root: { borderRadius: 999, padding: "10px 22px" },
      },
    },
    MuiTextField: {
      styleOverrides: {
        root: {
          "& .MuiOutlinedInput-root": { borderRadius: 16, backgroundColor: "#FFF9FA" },
        },
      },
    },
    MuiChip: { styleOverrides: { root: { borderRadius: 999, fontWeight: 700 } } },
  },
});
