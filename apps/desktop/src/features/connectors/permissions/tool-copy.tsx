const withoutPeriod = (text: string) => text.trim().replace(/[.\u3002]$/, "");

export function ConnectorToolCopy({ label, description }: { label: string; description?: string }) {
  return <div className="connector-tool-copy">
    <span>{label}</span>
    {description && withoutPeriod(description) !== withoutPeriod(label) && <p>{description}</p>}
  </div>;
}
