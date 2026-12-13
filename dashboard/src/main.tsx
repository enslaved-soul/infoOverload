import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import { SharedView } from "./pages/SharedView";
import "./styles.css";

// A share link (?share=<token>) opens just that dashboard, read-only, with no sign-in.
const share = new URLSearchParams(location.search).get("share");
createRoot(document.getElementById("root")!).render(<StrictMode>{share ? <SharedView token={share} /> : <App />}</StrictMode>);
