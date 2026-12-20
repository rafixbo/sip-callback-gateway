#!/bin/sh
# Router junk clean — tseeder ar SIP engine e haat dibe na.
echo "== Junk cleanup started =="
echo "Age free space:"
df -h /overlay 2>/dev/null | tail -n 1
echo ""
echo "Overlay te boro jinis gula:"
du -sh /overlay/upper/* 2>/dev/null | sort -h | tail -n 15
echo ""
echo "Safe junk delete hocche..."
# package lists / cache (re-downloaded when needed)
rm -rf /var/opkg-lists/* /var/cache/apk/* /etc/apk/cache/* 2>/dev/null
rm -rf /overlay/upper/var/opkg-lists/* /overlay/upper/var/cache/apk/* 2>/dev/null
# purano package file root e pore thakle
for f in /root/*.ipk /root/*.apk /overlay/upper/root/*.ipk /overlay/upper/root/*.apk; do
  case "$f" in *tseeder*) echo "skip (tseeder): $f" ;; *) [ -f "$f" ] && rm -f "$f" && echo "deleted: $f" ;; esac
done
# coredump / crash dump
rm -rf /overlay/upper/coredump /tmp/coredump /overlay/upper/var/crash/* 2>/dev/null
# luci cache (tmpfs, tobuo porishkar)
rm -rf /tmp/luci-* /tmp/luci/* 2>/dev/null
# purano log file overlay te thakle
find /overlay/upper/var/log -type f -name '*.log*' -delete 2>/dev/null
find /overlay/upper/root -maxdepth 1 -type f -name '*.log' -delete 2>/dev/null
echo ""
echo "Pore free space:"
df -h /overlay 2>/dev/null | tail -n 1
echo "== Cleanup done (tseeder + SIP engine untouched) =="
