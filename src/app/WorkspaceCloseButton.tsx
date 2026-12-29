import { t } from "../i18n";
import { IconClose } from "../ui/icons";
import { wailsNoDragRegionStyle } from "./platform";
import { useUi, type Workspace } from "./store";

export function WorkspaceCloseButton({ workspace, tabIndex }: { workspace: Workspace; tabIndex?: number }) {
  if (!workspace.closable) return null;
  const label = t("Close workspace {title}", { title: workspace.title });
  return (
    <button
      type="button"
      className="nx-tab-close nx-ws-close"
      style={wailsNoDragRegionStyle}
      tabIndex={tabIndex}
      aria-label={label}
      title={label}
      onClick={() => void useUi.getState().closeWorkspace(workspace.id)}
    >
      <IconClose size={18} strokeWidth={2} />
    </button>
  );
}
