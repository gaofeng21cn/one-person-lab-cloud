"""Standard 4+1 WebUI template registry loader (Phase C.1)."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any


SUPPORTED_WEBUI_TEMPLATES = (
    "medical-consult",
    "research-studio",
    "chat-copilot",
    "task-report",
    "headless-api",
)

_TEMPLATES_DIR = Path(__file__).resolve().parent / "templates"


def load_template_manifest(template_id: str) -> dict[str, Any]:
    if template_id not in SUPPORTED_WEBUI_TEMPLATES:
        raise ValueError(f"Unsupported webui_template: {template_id}")
    manifest_path = _TEMPLATES_DIR / template_id / "template.json"
    if not manifest_path.is_file():
        raise FileNotFoundError(f"Template manifest not yet packaged for Phase C.1: {template_id}")
    return json.loads(manifest_path.read_text(encoding="utf-8"))
