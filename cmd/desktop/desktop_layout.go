package main

// Windows on-disk layout shared by the installer and the portable package.
// Keep desktopInstallDirName in sync with the data root used by
// windowsDesktopDataRoot:
//
//	%LOCALAPPDATA%\WeKnora Lite\data   SQLite database, shared by both forms
//
// The database deliberately lives beside (not under) the program directory: the
// installer runs without elevation and the uninstaller removes $INSTDIR, so a
// database inside the program folder would either fail to be created or
// disappear on uninstall. The program directory itself is user-selectable at
// install time (the default is %LOCALAPPDATA%\Programs\WeKnora Lite); the
// updater recognises an installed copy by the uninstall.exe marker the installer
// writes, not by this path.
const desktopInstallDirName = "WeKnora Lite"
