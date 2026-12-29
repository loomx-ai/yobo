import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowLeft, ChevronRight, Copy, Monitor, Plus } from "lucide-react";
import { api } from "../../../../shared/api";
import type { GroupMember, GroupPeer, GroupStatus } from "../devices/desktop";
import { useErrorT, useT } from "../../i18n";
import { IconButton } from "../../components/icon-button";
import { Modal } from "../../components/modal";
import { getDesktop } from "../../platform/desktop";
import { copyText } from "../../platform/clipboard";

const groupPath = "/device-sync/group";
type PairCode = { code: string; expiresAt: string; address: string };
type Page = "overview" | "pair" | "incoming" | "waiting" | GroupPeer;

export function DevicesSettings({ status, onStatus }: {
  status?: GroupStatus; onStatus: (status: GroupStatus) => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [page, setPage] = useState<Page>("overview");
  const [mode, setMode] = useState<"code" | "enter">("code");
  const [windowCode, setWindowCode] = useState<PairCode>();
  const [now, setNow] = useState(Date.now());
  const [address, setAddress] = useState("");
  const [peerAddress, setPeerAddress] = useState("");
  const [code, setCode] = useState("");
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirm, setConfirm] = useState<{ text: string; apply: () => Promise<void> }>();
  const [deviceName, setDeviceName] = useState<string>();
  const heading = useRef<HTMLHeadingElement>(null);
  const previousPage = useRef(page);
  const incoming = status?.incoming;
  const outgoing = status?.outgoing;
  const localAddress = status?.localAddress || status?.route?.replace(/^https:\/\//, "");
  const peer = typeof page === "object" ? status?.members.find((member) => member.id === page.id) : undefined;
  useLayoutEffect(() => {
    if (previousPage.current === page) return;
    previousPage.current = page;
    heading.current?.closest(".settings-content")?.scrollTo(0, 0);
    heading.current?.focus({ preventScroll: true });
  }, [page]);
  useEffect(() => {
    if (getDesktop()?.platform) return;
    const controller = new AbortController();
    const refresh = () => void api<GroupStatus>(groupPath, undefined, "GET", controller.signal).then(onStatus).catch(() => {});
    refresh();
    const timer = setInterval(refresh, 1500);
    return () => { controller.abort(); clearInterval(timer); };
  }, [onStatus]);
  useEffect(() => {
    if (!windowCode || page !== "pair" || mode !== "code") return;
    const expiry = Date.parse(windowCode.expiresAt);
    if (expiry <= Date.now()) return;
    const timer = setInterval(() => {
      const current = Date.now();
      setNow(current);
      if (current >= expiry) clearInterval(timer);
    }, 250);
    return () => clearInterval(timer);
  }, [windowCode, page, mode]);

  const act = (apply: () => Promise<void>) => {
    if (busy) return;
    setBusy(true);
    setError("");
    void apply().catch((e: Error) => setError(e.message)).finally(() => setBusy(false));
  };
  const back = () => {
    setPage("overview");
    setError("");
  };
  const toggle = () => {
    const apply = async () => {
      onStatus(await api<GroupStatus>(groupPath, { enabled: !status?.enabled }));
      setWindowCode(undefined);
      setConfirm(undefined);
    };
    if (status?.enabled) setConfirm({ text: t("Close LAN sync? This device will leave the group and must pair again."), apply });
    else act(apply);
  };
  const generate = () => act(async () => {
    setWindowCode(await api<PairCode>(groupPath + "/pairing", {}));
    setNow(Date.now());
    setCopied(false);
  });
  const remaining = windowCode ? Math.max(0, Math.ceil((new Date(windowCode.expiresAt).getTime() - now) / 1000)) : 0;
  const cancelConfirm = () => {
    if (busy) return;
    setConfirm(undefined);
    setError("");
  };
  const title = page === "pair" ? t("Pair device") : page === "incoming" ? t("Confirm pairing") :
    page === "waiting" ? t("Pairing request") : typeof page === "object" ? peer?.name ?? page.name : t("Devices");
  const identity = (name: string, detail?: string) => <span className="device-identity"><Monitor size={19} aria-hidden="true" />
    <span><strong>{name}</strong>{detail && <small>{detail}</small>}</span></span>;
  const row = (member: GroupMember, detail: string, click?: () => void, online = false) => {
    const content = <>{identity(member.name)}<span className="device-row-trailing">
      <span className={online ? "device-connected" : "muted"}>{detail}</span>
      {click && <ChevronRight size={16} aria-hidden="true" />}</span></>;
    return click ? <button className="setting-row device-member-row" type="button" key={member.id} onClick={click}>{content}</button> :
      <div className="setting-row" key={member.id}>{content}</div>;
  };
  const waitingForPeer = page === "overview" && outgoing?.status === "waiting";
  const pairingRequests = <div className="device-pairing-requests" aria-live="polite">
    {(incoming || waitingForPeer) && <section className={page === "overview" ? "device-section" : undefined}>
      <h4>{t("Pairing requests")}</h4>
      <div className="section-card device-member-list">
        {incoming && row(incoming.member, t("Waiting for confirmation"), () => { setError(""); setPage("incoming"); })}
        {waitingForPeer && row({ id: "outgoing", name: outgoing.name, route: "" }, t("Waiting for the other device to confirm."), () => {
          setError(""); setPage("waiting");
        })}
      </div>
    </section>}
  </div>;

  return <section className="settings-section device-settings" aria-label={t("Devices")}>
    <div className={page === "overview" ? "settings-heading device-heading" : "settings-heading settings-detail-heading device-heading"}>
      {page !== "overview" && <IconButton icon={ArrowLeft} label={t("Back to devices")} onClick={back} disabled={busy} />}
      <h3 ref={heading} tabIndex={-1}>{title}</h3>
      {peer && <span className={peer.online ? "device-connected" : "muted"}>{t(peer.online ? "Connected" : "Offline")}</span>}
    </div>
    {!confirm && error && <p className="error-text" role="alert">{errorT(error)}</p>}
    {!status ? <p className="muted" role="status">{t("Loading…")}</p> : page === "overview" ? <>
      <div className="section-card settings-group">
        <div className="setting-row device-local-row">
          {identity(status.name, t("This device"))}
          <label className="device-switch">
            <span>{t("LAN sync")}</span>
            <input type="checkbox" role="switch" checked={status.enabled} onChange={toggle} disabled={busy} />
          </label>
        </div>
      </div>
      {pairingRequests}
      <section className="device-section" aria-labelledby="device-members-heading">
        <div className="device-section-heading">
          <h4 id="device-members-heading">{t("Group devices")}</h4>
          <button type="button" className="primary" disabled={!status.enabled || busy} onClick={() => {
            setPage("pair"); setMode("code"); setNow(Date.now()); setError("");
          }}><Plus size={15} aria-hidden="true" />{t("Pair device")}</button>
        </div>
        <div className="section-card device-member-list">
          {status.members.length ? status.members.map((member) => row(member, t(member.online ? "Connected" : "Offline"), () => {
            setPage(member); setPeerAddress(member.route); setError("");
          }, member.online)) : <p className="muted device-empty">{t(status.enabled ? "Pair a device on the same local network to sync." : "Turn on LAN sync to pair a device.")}</p>}
        </div>
      </section>
      <section className="device-section" aria-labelledby="device-lan-heading">
        <h4 id="device-lan-heading">{t("LAN settings")}</h4>
        <div className="section-card settings-group">
          <form className="device-pair device-name-form" onSubmit={(event) => {
            event.preventDefault();
            const name = deviceName?.trim();
            if (!name || name === status.name) return;
            act(async () => {
              onStatus(await api<GroupStatus>(groupPath, { name }));
              setDeviceName(undefined);
            });
          }}>
            <label>{t("Device name")}<input required disabled={busy} maxLength={80} value={deviceName ?? status.name}
              onChange={(event) => setDeviceName(event.target.value)} /></label>
            <div className="device-form-actions"><button className="secondary" disabled={busy || !deviceName?.trim() || deviceName.trim() === status.name}>{t("Save changes")}</button></div>
          </form>
          <div className="setting-row device-local-address">
            <span>{t("Local address")}</span>
            {localAddress ? <code dir="ltr" title={localAddress}>{localAddress}</code> : <span className="muted">{t("Unavailable")}</span>}
          </div>
        </div>
      </section>
    </> : page === "pair" ? <section className="device-pair">
      <div className="device-pair-tabs" role="group" aria-label={t("Pairing method")}>
        <button type="button" aria-pressed={mode === "code"} disabled={busy} onClick={() => { setMode("code"); setNow(Date.now()); setError(""); }}>{t("This device’s code")}</button>
        <button type="button" aria-pressed={mode === "enter"} disabled={busy} onClick={() => { setMode("enter"); setError(""); }}>{t("Enter pairing code")}</button>
      </div>
      {pairingRequests}
      {mode === "code" ? <>
        {windowCode && remaining ? <div className="section-card settings-group">
          <div className="setting-row device-code-row">
            <span className="device-pair-code"><code aria-label={t("Pairing code")}>{windowCode.code}</code>
              <IconButton icon={Copy} label={t("Copy pairing code")} disabled={busy} onClick={() => act(async () => {
                await copyText(windowCode.code);
                setCopied(true);
              })} /></span>
            <span className="device-code-expiry muted">{t("Expires in")} <time>{Math.floor(remaining / 60)}:{String(remaining % 60).padStart(2, "0")}</time></span>
          </div>
          <div className="setting-row"><span>{t("Device address")}</span><code>{windowCode.address}</code></div>
          <p className="muted device-feedback">{t("Enter this address and pairing code on the other device.")}</p>
          {copied && <p role="status" className="muted device-feedback">{t("Pairing code copied.")}</p>}
        </div> : <>
          <p className="muted">{t(windowCode ? "The pairing code expired." : "Pairing codes expire in five minutes and can be used once.")}</p>
          <div><button type="button" className="primary" disabled={busy} onClick={generate}>{t(windowCode ? "Generate a new code" : "Generate pairing code")}</button></div>
        </>}
      </> : <form className="device-pair device-pair-entry" onSubmit={(event) => {
        event.preventDefault();
        act(async () => {
          onStatus(await api<GroupStatus>(groupPath + "/join", { address: address.trim(), code }));
          setCode("");
          setPage("waiting");
        });
      }}>
        <label>{t("Other device address")}<input required disabled={busy} value={address} onChange={(event) => setAddress(event.target.value)} placeholder={t("Host name or IP address")} spellCheck={false} autoCapitalize="off" /></label>
        <label>{t("Pairing code")}<input required disabled={busy} inputMode="numeric" pattern="[0-9]{6}" value={code} autoComplete="off"
          onChange={(event) => setCode(event.target.value.replace(/[^0-9]/g, "").slice(0, 6))} /></label>
        <div className="device-form-actions"><button className="primary" disabled={busy || !address.trim() || code.length !== 6}>{t("Send pairing request")}</button></div>
      </form>}
    </section> : page === "incoming" ? incoming ? <section className="device-pair">
      <div className="section-card settings-group">{row(incoming.member, t("Requests to pair"))}</div>
      <p className="muted">{t("After approval, this device will sync with {names}.", { names: incoming.members.map((member) => member.name).join("、") })}</p>
      <div className="device-actions">{[true, false].map((approve) => <button key={String(approve)} className={approve ? "primary" : "secondary"}
        disabled={busy} onClick={() => act(async () => {
          onStatus(await api<GroupStatus>(groupPath + "/decision", { id: incoming.id, approve }));
          setWindowCode(undefined);
          back();
        })}>{t(approve ? "Confirm pairing" : "Decline")}</button>)}</div>
    </section> : <p className="muted">{t("The pairing request expired.")}</p> : page === "waiting" ?
      <p className="muted" role="status">{t(outgoing?.status === "approved" ? "Pairing complete." : outgoing?.status === "rejected" ? "The other device declined pairing." :
        outgoing?.status === "expired" || !outgoing ? "The pairing request expired." : outgoing.status === "conflict" ? "These devices already belong to different groups." : "Waiting for the other device to confirm.")}</p> :
      peer ? <section className="device-pair">
        <div className="section-card settings-group">
          <form className="device-pair setting-row-stacked" onSubmit={(event) => {
            event.preventDefault();
            act(async () => {
              const route = peerAddress.trim();
              const updated = await api<GroupStatus>(groupPath + "/members/" + peer.id + "/address", { address: route });
              setPeerAddress(updated.members.find((member) => member.id === peer.id)?.route ?? route);
              onStatus(updated);
            });
          }}>
            <label>{t("Device address")}<input value={peerAddress} disabled={busy} onChange={(event) => setPeerAddress(event.target.value)} spellCheck={false} autoCapitalize="off" /></label>
            <div className="device-form-actions"><button className="secondary" disabled={busy || !peerAddress.trim() || peerAddress.trim() === peer.route}>{t("Save address")}</button></div>
          </form>
        </div>
        <div><button type="button" className="secondary device-remove" disabled={busy} onClick={() => { setError(""); setConfirm({
          text: t("Remove {name}? The device will leave the group and must pair again.", { name: peer.name }),
          apply: async () => {
            onStatus(await api<GroupStatus>(groupPath + "/members/" + peer.id, undefined, "DELETE"));
            setConfirm(undefined);
            back();
          },
        }); }}>{t("Remove device")}</button></div>
      </section> : <p className="muted">{t("This device has left the group.")}</p>}
    {confirm && <Modal title={confirm.text} onClose={cancelConfirm} closeOnBackdrop={false} headerless className="device-confirmation">
      <div className="modal-content">
        <p>{confirm.text}</p>
        {error && <p className="error-text" role="alert">{errorT(error)}</p>}
        <div className="form-footer">
          <button className="secondary" disabled={busy} onClick={cancelConfirm}>{t("Cancel")}</button>
          <button className="primary" disabled={busy} onClick={() => act(confirm.apply)}>{t("Confirm")}</button>
        </div>
      </div>
    </Modal>}
  </section>;
}
