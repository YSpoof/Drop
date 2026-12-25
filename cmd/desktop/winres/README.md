# Windows resources

Icon, version and manifest of `Drop-win_x64.exe`. After a change here, run
`make winres` and commit `../rsrc_windows_amd64.syso`, which `go build` links
into the program.

The `.syso` is committed, so it cannot hold the build identifier of each build.
The version is `2.0.0.<ClientVersion>`: change it with
`internal/build.ClientVersion`.
