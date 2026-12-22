import {createRoot} from "react-dom/client";
import {Recording} from "./Recording";
import "../style.css";
import "./shared.css";

createRoot(document.getElementById("recording") as HTMLElement).render(<Recording/>);
