#!/system/bin/sh
# Magisk late_start service: keep the daemon running. The daemon installs/updates
# the camera app from $MODDIR/bridge.apk itself.
#
# Rollback: remote ADB is served by the daemon, so a broken update would lock us
# out until USB is plugged in. A binary that stays up for $HEALTHY_SECS is saved
# as pixel-kvm.good; if the current binary dies quickly $MAX_FAILS times in a
# row, pixel-kvm.good is restored.
MODDIR=${0%/*}
STATE=/data/adb/pixel-kvm
BIN=$MODDIR/pixel-kvm
GOOD=$STATE/pixel-kvm.good
RUN=$STATE/run/pixel-kvm  # copy of $BIN taken at start, so a deploy can't change what we judge
LOG=$STATE/pixel-kvm.log
HEALTHY_SECS=60
MAX_FAILS=3
mkdir -p $STATE/run

until [ "$(getprop sys.boot_completed)" = 1 ]; do sleep 2; done

# The phone sits on USB power around the clock; holding the battery at 100%
# ages it fast (and old Pixel 6a batteries are prone to swelling). Stop
# charging at 80% and resume below 75%. These Pixel charger nodes reset on boot.
CHARGER=/sys/devices/platform/google,charger
if [ -w $CHARGER/charge_stop_level ]; then
  echo 80 > $CHARGER/charge_stop_level
  echo 75 > $CHARGER/charge_start_level
fi

log() { echo "$(date -u '+%Y/%m/%d %H:%M:%S') [service] $*" >> $LOG; }

fails=0
# Extra daemon flags (e.g. --allow someone@example.com) can go in $STATE/args.
while true; do
  if [ -f $LOG ] && [ "$(stat -c %s $LOG)" -gt 1048576 ]; then
    mv $LOG $LOG.1
  fi
  ARGS=$(cat $STATE/args 2>/dev/null)
  cmp -s $BIN $RUN || { cp $BIN $RUN.tmp && chmod 755 $RUN.tmp && mv $RUN.tmp $RUN; }
  start=$(date +%s)
  # shellcheck disable=SC2086
  $RUN --state-dir $STATE --bridge-apk $MODDIR/bridge.apk $ARGS >> $LOG 2>&1
  code=$?
  ran=$(($(date +%s) - start))
  log "pixel-kvm exited ($code) after ${ran}s; restarting in 5s"

  if [ $ran -ge $HEALTHY_SECS ]; then
    fails=0
    if ! cmp -s $RUN $GOOD; then
      cp $RUN $GOOD.tmp && sync && mv $GOOD.tmp $GOOD && log "saved current binary as known-good"
    fi
  else
    fails=$((fails + 1))
    if [ $fails -ge $MAX_FAILS ] && [ -f $GOOD ] && ! cmp -s $RUN $GOOD; then
      log "binary failed $fails times in a row; rolling back to known-good"
      cp $RUN $STATE/pixel-kvm.bad
      cp $GOOD $BIN.tmp && chmod 755 $BIN.tmp && mv $BIN.tmp $BIN && sync
      fails=0
    fi
  fi
  sleep 5
done
