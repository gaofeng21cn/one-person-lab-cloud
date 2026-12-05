import { ArrowLeft, SlidersHorizontal, ToggleLeft } from "lucide-react";

import type { RouteDisabledModuleInfo } from "../../app/feature-modules.ts";
import { Button } from "./Button.tsx";

export interface FeatureDisabledPanelProps {
  info: RouteDisabledModuleInfo;
  isOperator?: boolean;
  onBack: () => void;
  onManageFeatures?: () => void;
}

export function FeatureDisabledPanel({
  info,
  isOperator = false,
  onBack,
  onManageFeatures
}: FeatureDisabledPanelProps) {
  return (
    <section
      aria-label={info.title}
      className="panel feature-disabled-panel"
      data-disabled-feature={info.featureKey || "desktop"}
    >
      <div className="panel-title">
        <div className="panel-title__inline">
          <ToggleLeft aria-hidden size={20} />
          <h2>{info.title}</h2>
        </div>
      </div>
      <p className="feature-disabled-panel__desc">{info.description}</p>
      <div className="feature-disabled-panel__actions">
        <Button onClick={onBack} size="sm" variant="outline">
          <ArrowLeft aria-hidden size={15} />返回概览
        </Button>
        {isOperator && onManageFeatures ? (
          <Button color="primary" onClick={onManageFeatures} size="sm">
            <SlidersHorizontal aria-hidden size={15} />前往能力开关管理
          </Button>
        ) : null}
      </div>
    </section>
  );
}
