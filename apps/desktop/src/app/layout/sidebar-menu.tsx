import { useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ArrowDown, ArrowUp, Check, ChevronRight, Folder, FolderPlus, Laptop, Monitor, MonitorUp, Pencil, Pin, PinOff, Trash2 } from "lucide-react";
import type { Bot, BotGroup } from "../../../../shared/schema";
import { useErrorT, useT } from "../../i18n";

export const GROUP_RENAME_KEY = "F2";

export type SidebarItem = (
  { kind: "bot"; item: Pick<Bot, "id" | "name" | "pinned" | "groupId">; environment?: string; conversation?: string } |
  { kind: "group"; item: BotGroup; environment?: string }
);
export type SidebarTarget = { x: number; y: number; trigger: HTMLElement } & SidebarItem;
export type SidebarDialog = { kind: "rename-bot" | "delete-bot" | "delete-group"; id: string; name: string };
type SidebarAction = SidebarDialog | { kind: "rename-group"; id: string; name: string } | { kind: "create-group"; id: string; name: string };

import type { MigrationChoice } from "../../features/devices/migration";

export function SidebarMenu({ target, groups, moveBlocked, deleteBlocked, renameBlocked, migration, onClose, onDialog, onMove, onUpdate }: {
  target: SidebarTarget;
  groups: BotGroup[];
  moveBlocked?: string;
  deleteBlocked?: string;
  renameBlocked?: string;
  migration?: { choices: MigrationChoice[]; blocked?: string; onChoose: (choice: MigrationChoice) => void };
  onClose: () => void;
  onDialog: (dialog: SidebarAction) => void;
  onMove: (groupId: string) => void;
  onUpdate: (path: string, value: unknown) => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const menu = useRef<HTMLDivElement>(null);
  const submenu = useRef<HTMLDivElement>(null);
  const move = useRef<HTMLButtonElement>(null);
  const migrate = useRef<HTMLButtonElement>(null);
  const reasonId = useId();
  const blockedMigration = migration?.blocked ? errorT(migration.blocked) : undefined;
  const [open, setOpen] = useState<"move" | "migration">();
  const moving = open === "move" && !moveBlocked;
  const migrating = open === "migration" && !blockedMigration;
  const anchor = moving ? move : migrate;
  const remote = !!target.environment;
  useLayoutEffect(() => {
    const el = menu.current!;
    el.showPopover();
    el.querySelector<HTMLButtonElement>("button:not(:disabled)")?.focus({ preventScroll: true });
    const dismiss = ({ target: origin, type }: Event) => {
      if (origin instanceof Node && (el.contains(origin) || (type === "scroll" && !origin.contains(target.trigger)))) return;
      el.hidePopover();
    };
    document.addEventListener("pointerdown", dismiss, true);
    window.addEventListener("resize", dismiss);
    window.addEventListener("scroll", dismiss, true);
    return () => {
      document.removeEventListener("pointerdown", dismiss, true);
      window.removeEventListener("resize", dismiss);
      window.removeEventListener("scroll", dismiss, true);
      if (target.trigger.isConnected && (el.contains(document.activeElement) || document.activeElement === document.body))
        target.trigger.focus({ preventScroll: true });
    };
  }, [target]);
  useLayoutEffect(() => {
    const el = menu.current!;
    const rect = el.getBoundingClientRect();
    el.style.left = `${Math.max(8, Math.min(target.x, window.innerWidth - rect.width - 8))}px`;
    el.style.top = `${Math.max(8, Math.min(target.y, window.innerHeight - rect.height - 8))}px`;
    if ((open === "migration" && blockedMigration) || (open === "move" && moveBlocked)) {
      setOpen(undefined);
      if (document.activeElement === document.body) (open === "move" ? move : migrate).current?.focus({ preventScroll: true });
    }
  }, [target, open, blockedMigration, moveBlocked, deleteBlocked, renameBlocked]);
  useLayoutEffect(() => {
    if ((!moving && !migrating) || !submenu.current || !anchor.current) return;
    const parent = menu.current!;
    const rect = parent.getBoundingClientRect();
    const sub = submenu.current;
    const subRect = sub.getBoundingClientRect();
    const rightSpace = window.innerWidth - rect.right - 8;
    const opensLeft = rightSpace < subRect.width && rect.left - 8 > rightSpace;
    const left = opensLeft ? rect.left - subRect.width : rect.right;
    const firstItem = sub.firstElementChild?.getBoundingClientRect();
    const top = anchor.current.getBoundingClientRect().top - (firstItem ? firstItem.top - subRect.top + sub.scrollTop : 0);
    sub.style.left = `${Math.max(8, Math.min(left, window.innerWidth - subRect.width - 8)) - rect.left - parent.clientLeft}px`;
    sub.style.top = `${Math.max(8, Math.min(top, window.innerHeight - subRect.height - 8)) - rect.top - parent.clientTop}px`;
  }, [target, moving, migrating, anchor, groups.length, migration?.choices.length, deleteBlocked]);
  const dialog = (kind: SidebarAction["kind"]) => onDialog({ kind, id: target.item.id, name: kind === "create-group" ? "" : target.item.name });
  const groupIndex = groups.findIndex((g) => g.id === target.item.id);
  const currentGroup = target.kind === "bot" ? groups.find((group) => group.id === target.item.groupId) : undefined;
  // Native secondary clicks dismiss auto popovers during the opening event.
  return createPortal(
    <div ref={menu} popover="manual" className={"floating-menu sidebar-menu" + (remote && target.kind === "group" ? " remote-group-menu" : "")} role="menu" aria-label={target.item.name}
      onToggle={(e) => { if (e.newState === "closed") onClose(); }}
      onContextMenu={(e) => e.preventDefault()}
      onKeyDown={(e) => {
        const inSubmenu = submenu.current?.contains(document.activeElement);
        if (e.key === GROUP_RENAME_KEY && target.kind === "group" && target.item.id !== "ungrouped") {
          e.preventDefault();
          if (!renameBlocked) dialog("rename-group");
        } else if (e.key === "ArrowRight" && (document.activeElement === move.current || document.activeElement === migrate.current)) {
          e.preventDefault();
          if (document.activeElement?.getAttribute("aria-disabled") === "true") return;
          setOpen(document.activeElement === move.current ? "move" : "migration");
          requestAnimationFrame(() => submenu.current?.querySelector<HTMLButtonElement>("button:not(:disabled)")?.focus());
        } else if ((e.key === "ArrowLeft" || e.key === "Escape") && open) {
          e.preventDefault();
          e.stopPropagation();
          setOpen(undefined);
          anchor.current?.focus({ preventScroll: true });
        } else if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          menu.current?.hidePopover();
        } else if (e.key === "Tab") {
          target.trigger.focus({ preventScroll: true });
          menu.current?.hidePopover();
        } else if (["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) {
          e.preventDefault();
          const root = inSubmenu ? submenu.current! : menu.current!;
          const buttons = [...root.querySelectorAll<HTMLButtonElement>(":scope > button:not(:disabled)")];
          const i = buttons.indexOf(document.activeElement as HTMLButtonElement);
          const next = e.key === "Home" ? 0 : e.key === "End" ? buttons.length - 1 : (i + (e.key === "ArrowDown" ? 1 : -1) + buttons.length) % buttons.length;
          buttons[next]?.focus({ preventScroll: !inSubmenu });
        }
      }}>
      {target.kind === "bot" ? <>
        {!remote && <button role="menuitem" onPointerEnter={() => setOpen(undefined)} onClick={() => onUpdate(`/bots/${target.item.id}/sidebar`, { pinned: !target.item.pinned })}>
          {target.item.pinned ? <PinOff size={17} /> : <Pin size={17} />}{target.item.pinned ? t("Unpin") : t("Pin")}
        </button>}
        <button ref={move} role="menuitem" aria-label={t("Move to")} aria-haspopup={moveBlocked ? undefined : "menu"}
          aria-expanded={moveBlocked ? undefined : moving} aria-disabled={!!moveBlocked} aria-describedby={moveBlocked ? reasonId + "-move" : undefined}
          onPointerEnter={() => setOpen(moveBlocked ? undefined : "move")} onClick={() => { if (!moveBlocked) setOpen("move"); }}>
          <Folder size={17} /><span className="sidebar-menu-copy">{t("Move to")}
            {moveBlocked && <small id={reasonId + "-move"}>{errorT(moveBlocked)}</small>}
          </span>
          {!moveBlocked && <ChevronRight size={16} className="submenu-arrow" />}
        </button>
        {!!migration?.choices.length && <button ref={migrate} role="menuitem" aria-label={t("Move conversation to device")}
          aria-haspopup={blockedMigration ? undefined : "menu"} aria-expanded={blockedMigration ? undefined : migrating}
          aria-disabled={!!blockedMigration} aria-describedby={blockedMigration ? reasonId + "-migration" : undefined}
          onPointerEnter={() => setOpen(blockedMigration ? undefined : "migration")}
          onClick={() => { if (!blockedMigration) setOpen("migration"); }}>
          <MonitorUp size={17} />
          <span className="sidebar-menu-copy">{t("Move conversation to device")}
            {blockedMigration && <small id={reasonId + "-migration"}>{blockedMigration}</small>}
          </span>
          {!blockedMigration && <ChevronRight size={16} className="submenu-arrow" />}
        </button>}
        {!remote && <button role="menuitem" onPointerEnter={() => setOpen(undefined)} onClick={() => dialog("rename-bot")}><Pencil size={17} />{t("Rename Bot")}</button>}
        <hr />
        <button role="menuitem" className="danger-text" aria-label={t("Delete")} aria-disabled={!!deleteBlocked}
          aria-describedby={deleteBlocked ? reasonId + "-delete" : undefined}
          onPointerEnter={() => setOpen(undefined)} onClick={() => { if (!deleteBlocked) dialog("delete-bot"); }}>
          <Trash2 size={17} /><span className="sidebar-menu-copy">{t("Delete")}
            {deleteBlocked && <small id={reasonId + "-delete"}>{errorT(deleteBlocked)}</small>}
          </span>
        </button>
        {moving && <div ref={submenu} role="menu" aria-label={t("Move to")} className="floating-menu sidebar-submenu">
          {groups.filter((g) => g.id !== "ungrouped").map((g) => <button key={g.id} role="menuitemradio" aria-checked={currentGroup?.id === g.id} onClick={() => onMove(g.id)}>
            {currentGroup?.id === g.id ? <Check size={17} /> : <Folder size={17} />}<span>{g.name}</span>
          </button>)}
          <button role="menuitemradio" aria-checked={!currentGroup} onClick={() => onMove("")}>
            {!currentGroup ? <Check size={17} /> : <Folder size={17} />}{t("Ungrouped")}
          </button>
          <hr />
          <button role="menuitem" onClick={() => dialog("create-group")}><FolderPlus size={17} />{t("Create group")}</button>
        </div>}
        {migrating && <div ref={submenu} role="menu" aria-label={t("Move conversation to device")} className="floating-menu sidebar-submenu">
          {migration?.choices.map((choice) => <button key={choice.id} role="menuitem" disabled={!!choice.unavailable}
            onClick={() => migration.onChoose(choice)}>
            {choice.local ? <Laptop size={17} /> : <Monitor size={17} />}<span>{choice.name}</span>
            {choice.unavailable && <small>{errorT(choice.unavailable)}</small>}
          </button>)}
        </div>}
      </> : <>
        {target.item.id !== "ungrouped" && <button role="menuitem" aria-label={t("Rename group")} aria-keyshortcuts={GROUP_RENAME_KEY}
          aria-disabled={!!renameBlocked} aria-describedby={renameBlocked ? reasonId + "-rename" : undefined}
          onClick={() => { if (!renameBlocked) dialog("rename-group"); }}>
          {!remote && <Pencil size={17} />}
          <span className="sidebar-menu-copy">{t("Rename group")}
            {renameBlocked && <small id={reasonId + "-rename"}>{errorT(renameBlocked)}</small>}
          </span>
          {!renameBlocked && <kbd aria-hidden="true">{GROUP_RENAME_KEY}</kbd>}
        </button>}
        {!remote && <>
          <button role="menuitem" disabled={groupIndex <= 0} onClick={() => onUpdate(`/bot-groups/${target.item.id}`, { direction: "up" })}><ArrowUp size={17} />{t("Move up")}</button>
          <button role="menuitem" disabled={groupIndex < 0 || groupIndex === groups.length - 1} onClick={() => onUpdate(`/bot-groups/${target.item.id}`, { direction: "down" })}><ArrowDown size={17} />{t("Move down")}</button>
          {target.item.id !== "ungrouped" && <><hr />
          <button role="menuitem" className="danger-text" onClick={() => dialog("delete-group")}><Trash2 size={17} />{t("Delete")}</button></>}
        </>}
      </>}
    </div>, document.body,
  );
}
