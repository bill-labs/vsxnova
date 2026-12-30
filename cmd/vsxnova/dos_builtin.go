package main

import "slices"

var consoleCommandNames = []string{"CALL", "MODE", "COLOR", "CAL", "DATE"}

var dosCommandNames = []string{
	"ALIAS", "ATTRIB", "BASIC", "BLOAD", "CD", "CHDIR", "CLS", "COPY", "DEL", "DELAY", "DESCRIBE", "DIR", "DIRB", "ECHO", "ECHO.", "ECHOS", "ECHOS.",
	"ERASE", "FFIND", "FOR", "FREE", "HELP", "HISTORY", "IF", "INKEY", "INPUT", "LIST", "MD", "MKDIR", "MOVE", "PATH", "PAUSE", "PRINT", "RD", "REM", "REN", "RENAME", "RMDIR",
	"SELECT", "SET", "TIMER", "TOUCH", "TREE", "TYPE", "UNALIAS", "UNSET", "VERIFY", "WHICH", "XCOPY",
}

var dos2CommandNames = []string{"ATDIR", "CDD", "CDPATH", "CONCAT", "MVDIR", "POPD", "PUSHD", "RNDIR", "TEE"}
var cpmCommandNames = []string{"SAVE", "USER"}

// Command dispatch and WHICH use the same mode and batch restrictions.
func (d *dosShell) hasDOSBuiltin(name string) bool {
	if slices.Contains(dosCommandNames, name) || slices.Contains(consoleCommandNames, name) {
		return true
	}
	if slices.Contains(dos2CommandNames, name) {
		return d.DOS2()
	}
	if slices.Contains(cpmCommandNames, name) {
		return d.Compatibility() == "CPM22"
	}
	switch name {
	case "COMPAT", "DRVMAP", "GOTO", "SHIFT", "SETLOCAL", "ENDLOCAL":
		return true
	case "VER":
		return d.DOS2()
	case "ON", "IFF", "ELSEIFF", "ELSE", "THEN", "ENDIFF", "DO", "ENDDO", "SWITCH", "CASE", "DEFAULT", "ENDSWITCH",
		"TEXT", "ENDTEXT", "GOSUB", "RETURN", "QUIT", "CANCEL":
		return d.batch != nil
	case "END":
		return d.batch != nil && d.batch.btm
	case "LEAVE", "ITERATE":
		return d.activeDo(1) != nil
	}
	return false
}
