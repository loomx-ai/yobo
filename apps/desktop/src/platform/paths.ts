export function directoryLabel(path: string) {
  if (/^[a-z]:[\\/]$/i.test(path)) return path;
  return path.split(/[\\/]/).filter(Boolean).at(-1) || path;
}

export function directoryPrefix(path: string) {
  return path.slice(0, Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\")) + 1);
}
