import { Select } from "../../components/select";

export function SyncSelect({ native, value, label, options, onChange, disabled }: {
  native?: boolean; disabled?: boolean; value: string; label: string; options: { value: string; label: string }[]; onChange: (value: string) => void;
}) {
  if (native) return <div className="sync-row"><span>{label}</span><Select {...{ value, label, options, onChange, disabled }} /></div>;
  return <label>{label}
    <select value={value} disabled={disabled} onChange={(event) => onChange(event.target.value)}>
      {options.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select>
  </label>;
}
