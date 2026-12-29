import type { ReactNode } from "react";
import { X } from "lucide-react";
import { PanelResizer } from "../../../components/layout/panel-resizer";
import { detailsWidth, DETAILS_DEFAULT, DETAILS_MIN, type usePanels } from "../../../components/layout/use-panels";
import { IconButton } from "../../../components/icon-button";
import { useT } from "../../../i18n";

export const botDetailsId = "bot-details";

export function DetailsPanel({ showDetails, closeDetails, panels, header, headerClassName, bodyKey, children }: {
  showDetails: boolean;
  closeDetails: () => void;
  panels: ReturnType<typeof usePanels>;
  header?: ReactNode;
  headerClassName?: string;
  bodyKey?: string;
  children: ReactNode;
}) {
  const t = useT();
  const { panelMax, visiblePanelWidth, setPanelWidth, setResizingDetails } = panels;
  return <aside className="details-panel" id={botDetailsId} aria-label={t("Bot details")}
    aria-hidden={!showDetails} inert={!showDetails}>
    <PanelResizer
      className="details-resizer"
      side="left"
      label={t("Resize details panel")}
      controls={botDetailsId}
      min={Math.min(DETAILS_MIN, panelMax)}
      max={panelMax}
      value={visiblePanelWidth}
      disabled={!showDetails}
      onResize={(value) => setPanelWidth(detailsWidth(value, panelMax))}
      onResizingChange={setResizingDetails}
      onReset={() => setPanelWidth(detailsWidth(DETAILS_DEFAULT, panelMax))}
    />
    <header className={headerClassName}>
      {header}
      <IconButton icon={X} label={t("Close details")} onClick={closeDetails} />
    </header>
    <div className="details-body" key={bodyKey}>{children}</div>
  </aside>;
}
