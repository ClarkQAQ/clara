export LC_ALL=C
metric() { [ -n "$2" ] && printf 'clara.status.%s=%s\n' "$1" "$2"; }

platform=$(uname -s)
# Keep the first marker separate from any shell startup output.
printf '\n'
case "$platform" in
  Linux) metric os linux ;;
  Darwin) metric os macos ;;
  *) metric os "$platform"; exit 0 ;;
esac
metric arch "$(uname -m)"
metric hostname "$(uname -n)"

df -Pk "$HOME" | awk 'NR == 2 {
  for (i = 5; i < NF; i++) if ($i ~ /^[0-9]+%$/ && $(i-3) > 0) {
    printf "clara.status.disk_bytes=%.0f\nclara.status.disk_used=%.0f\n", $(i-3) * 1024, $(i-2) * 1024
    for (j = 1; j <= i; j++) sub(/^[^[:space:]]+[[:space:]]+/, "")
    print "clara.status.volume=" $0
    exit
  }
}'

if [ "$platform" = Linux ]; then
  awk '/^MemTotal:/ {printf "clara.status.memory_bytes=%.0f\n", $2 * 1024}
       /^MemAvailable:/ {printf "clara.status.memory_available=%.0f\n", $2 * 1024}' /proc/meminfo
  awk '{print "clara.status.load_1=" $1}' /proc/loadavg
  awk '/^cpu[0-9]/ {n++} END {if (n) print "clara.status.cpus=" n}' /proc/stat
  # Guest time is already included in user and nice time.
  cpu() { awk '/^cpu / {printf "%.0f %.0f\n", $2+$3+$4+$5+$6+$7+$8+$9, $5+$6; exit}' /proc/stat; }
  before=$(cpu)
  sleep 1
  after=$(cpu)
  awk -v a="$before" -v b="$after" 'BEGIN {
    if (split(a, x) == 2 && split(b, y) == 2 && y[1] > x[1])
      print "clara.status.cpu_percent=" 100 * (1 - (y[2]-x[2]) / (y[1]-x[1]))
  }'
else
  metric cpus "$(sysctl -n hw.logicalcpu)"
  metric memory_bytes "$(sysctl -n hw.memsize)"
  sysctl -n vm.loadavg | awk '$1 == "{" {print "clara.status.load_1=" $2}'
  vm_stat | awk '/page size of/ {size=$8}
    /^Pages (free|inactive|speculative):/ {pages+=$3; seen++}
    END {if (size && seen == 3) printf "clara.status.memory_available=%.0f\n", size * pages}'
  # The first top report is cumulative. Only use the interval report.
  top -l 2 -s 1 -n 0 | awk '/^CPU usage:/ && ++n == 2 && $NF == "idle" {
    print "clara.status.cpu_percent=" 100 - $(NF-1)
  }'
fi
