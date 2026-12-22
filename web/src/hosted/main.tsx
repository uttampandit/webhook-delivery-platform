import { createRoot } from "react-dom/client";
import { Recording } from "./Recording";
import "../style.css";
import "./shared.css";

import { ReportDetail } from "../ReportDetail";
import "../ci.css";

const root = document.getElementById("recording");
if (root) createRoot(root).render(<Recording rules={JSON.parse(root.dataset.rules || "{}")} />);
for (const node of document.querySelectorAll<HTMLElement>("[data-report]")) {
  if (node.dataset.report && node.dataset.repo)
    createRoot(node).render(
      <ReportDetail repo={node.dataset.repo} report={JSON.parse(node.dataset.report)} />,
    );
}
