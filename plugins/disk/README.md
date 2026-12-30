# Disk plugin

The disk plugin checks local filesystems on Linux, macOS and FreeBSD.
Set `path` to an existing file or directory on the filesystem you want to
monitor. When running Goplum in Docker, mount a directory from that filesystem
into the container and use its path inside the container. A read-only mount
is sufficient.

Both checks require `at_least_percent` to be greater than 0 and at most 100.
A reading exactly at the threshold passes. The measured percentage is
available as `{available_percent}` in [alert messages](../../README.md#custom-messages).
If Goplum can't read the path or determine the total, the check fails
without reporting a percentage.

## Checks

### disk.space

```goplum
check disk.space "data volume" {
  path = "/data"
  at_least_percent = 10
}
```

This example fails when the space available to unprivileged users falls below 10% of the
total capacity. Blocks reserved for privileged users count towards the total
but are excluded from the available space.

### disk.inodes

```goplum
check disk.inodes "mail spool" {
  path = "/var/spool/mail"
  at_least_percent = 2.5
}
```

This example fails when fewer than 2.5% of the filesystem's inodes are free. This can
happen on a volume with many small files even when plenty of space remains.
Use this check only on filesystems that report an inode count.
