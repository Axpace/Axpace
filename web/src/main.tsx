import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./kit/stageshow.css";
import "./styles/tokens.css";
import "./styles/landing.css";
import App from "./App";
import { CardPage } from "./card/CardPage";

// /c/<카드 ID> 는 공유된 작업환경 카드 페이지.
const cardId = location.pathname.match(/^\/c\/([0-9a-f-]{36})\/?$/i)?.[1];

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    {cardId ? <CardPage id={cardId} /> : <App />}
  </StrictMode>,
);
