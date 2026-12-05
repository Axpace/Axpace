import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./kit/stageshow.css";
import "./styles/tokens.css";
import "./styles/landing.css";
import "./styles/pages.css";
import App from "./App";
import { LocaleProvider } from "./i18n";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <LocaleProvider>
      <App />
    </LocaleProvider>
  </StrictMode>,
);
