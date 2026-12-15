export function resources(l?: { memory_mb: number; cpus: number } | null) {
  if (!l) return "limited memory and CPU";
  const mem =
    l.memory_mb % 1024 ? l.memory_mb + " MiB" : l.memory_mb / 1024 + " GiB";
  return mem + " of memory and " + l.cpus + " CPU";
}
