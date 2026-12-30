package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

var dosFileHelp = map[string]string{
	"@FILEDATE": "@FILEDATE[path[,W|A|C[,format]]]\r\nRead a date from the first matching DOS entry, including directories.\r\nW is modified (default), A accessed and C created. Formats 0 and 1 are\r\nMM/DD/YY, 2 DD/MM/YY, 3 YY/MM/DD, 4 YYYY-MM-DD and 5 YYYY-Www-d.\r\nAn unavailable date expands to an empty string.",
	"@FILETIME": "@FILETIME[path[,W|A|C[,S]]]\r\nRead a time from the first matching DOS entry, including directories.\r\nW is modified (default), A accessed and C created. Add S for seconds.\r\nAn unavailable time expands to an empty string.",

	"@INDEX":   "@INDEX[text,needle[,occurrence]]\r\nFind a case-insensitive match at a zero-based character position, or return -1.\r\nCount from the left with a positive occurrence, from the right with a negative\r\none, or count all matches with 0.",
	"@TIMER":   "@TIMER[1|2|3]\r\nRead the elapsed time of a running timer as H:MM:SS.hh, or zero if stopped.",
	"@WORD":    "@WORD[[\"separators\",]index,text]\r\nExtract a word by zero-based index. Use -0 for the last word, -1 for the\r\npreceding word. Separators default to space, tab and comma.",
	"PRINT":    dosPrintHelp,
	"BATCH":    "Run NAME.BAT or NAME.BTM, or use CALL NAME.BTM to return to the caller.\r\nUse %& for all arguments or %2& for the tail. BTM also supports %0 through %255.\r\nUse :label or a case-sensitive ~label in BTM. END stops the current BTM.\r\nEnd a command line with %= to continue it on the next line.",
	"COMPOUND": "Use ^ for a sequence, && on success, and || on failure.\r\nUse (command ^ command) to group commands. SET SEPAR OFF disables ^.\r\nDOS2 supports | for a pipe, |& to include errors, and >& or >&> to redirect errors.",
	"SHIFT":    "SHIFT [/n] shifts batch arguments left starting at index n (default 0).",
	"END":      "END stops the current BTM file and resumes its caller.",
	"TEXT":     "TEXT prints the literal lines up to ENDTEXT in a batch file.\r\nPut both commands on separate lines. Apply DOS2 redirection or a pipe to TEXT.",
	"ENDTEXT":  "ENDTEXT closes a TEXT block and takes no arguments.",
	"GOTO":     "GOTO label jumps to :label or to ~label in a BTM file.",
	"ATTRIB":   "ATTRIB +attribute|-attribute [...] [/H] [/S] [/P] filespec [+ filespec ...]\r\nUse R (read-only), H (hidden), S (system) or A (archive).\r\n/H includes hidden files. /S includes system files.",
	"ATDIR":    "ATDIR +H|-H [/H] [/P] path [+ path ...]\r\nChange the hidden attribute on directories. /H includes hidden directories.",
	"DESCRIBE": "DESCRIBE filespec [\"description\"]\r\nDescriptions are stored in the directory's DESCRIPT.ION file. Use \"\" to remove one.",
	"EXCEPT":   "EXCEPT (filespec [...]) command\r\nExclude matching entries from the command's shell file selections.",
	"GLOBAL":   "GLOBAL [/Q] [/I] command\r\nRun in the current directory and its subdirectories. /Q skips headings. /I continues after command errors.",
	"COPY":     "COPY [/Y] [/V] [/A|/B] source [source ...] [destination]\r\nCOPY [/Y] [/V] [/A|/B] source+source[+...] [destination]\r\nCOPY /S [/Y] [/V] [/H] source [destination]\r\n/V checks source and output for this command. See HELP VERIFY.",
	"CONCAT":   "CONCAT [/A|/B] [/H] [/S] [/P] [/V] source [+ source ...] destination\r\nJoin files. /A (default) uses Ctrl+Z as text EOF. /B copies all bytes.\r\nA mode following a filename applies only to that file.\r\n/H includes hidden files, /S includes system files, /P pages the listing.\r\n/V checks both inputs and output. See HELP VERIFY.",
	"XCOPY":    "XCOPY source [destination] [/V] [/S] [/E] [/H] [/A] [/T] [/Y] [/Dx]\r\n/S includes subdirectories. /E also keeps empty directories. /H includes hidden entries.\r\n/A selects archived files. /T uses the current time. /D sets the overwrite policy.\r\n/V checks source and output for this command. See HELP VERIFY.",
	"MOVE":     "MOVE [/Y] [/V] file [file ...] destination\r\n/V checks inter-drive copies. Same-drive MOVE renames files.",
	"VERIFY":   "VERIFY [ON|OFF]\r\nVERIFY shows the current setting. Default: OFF.\r\nON reads back written blocks and rereads each source to check its contents.\r\nOFF checks metadata only. FAT can miss changes with the same size and time.\r\nCOPY, XCOPY, CONCAT and inter-drive MOVE accept /V for one command.\r\nThe setting also applies to VSX BASIC COPY.",
	"SAVE":     "SAVE pages [drive:]filename\r\nSave 256-byte pages starting at 0100h in the current CP/M user area.",
	"USER":     "USER n\r\nSelect CP/M user area 0 through 15 on all drives.",
	"DIR":      "DIR [/A] [/B] [/W] [/P] [/S] [/O[:order]] [path or pattern ...]\r\n/S searches subdirectories. /B /S prints full DOS paths.\r\n/O groups directories and sorts names. Keys: G directories, N name, A character order, E extension, D date, S size. Prefix a key with - to reverse it. R reverses the entire order.\r\nSET DIRK=10K controls the KiB threshold and suffix. See HELP DIRK.",
	"DIRB":     "DIRB uses DIR syntax and displays all sizes in bytes.",
	"DIRK":     "SET DIRK=[threshold[suffix]|OFF]\r\nDefault: show sizes of at least 10 KiB as rounded KiB with K suffix.\r\nOFF or 0 keeps file sizes in bytes and shows totals from 1 KiB.\r\nFor example SET DIRK=100KB sets a 100 KiB threshold and KB suffix.",
	"FREE":     "FREE [drive:]\r\nShow the volume label and its total, used and available space in KiB.\r\nA folder drive reports the space of its host filesystem.",
	"RANGES":   "DIR, DIRB, COPY, XCOPY, MOVE and DEL accept file ranges.\r\n/[s1K,8K] matches sizes in bytes, including both ends.\r\n/[d2026-12-01,2026-12-31] matches modification dates.\r\n/[t09:00,17:00] matches times of day. Combine ranges to require all.\r\nUse -n or +n for days or minutes relative to the current value or first limit.",
	"TOUCH":    dosTouchUsage + "\r\nSet file modification times. /C creates an empty file by exact name.\r\nUse /Dyyyy-mm-dd, /Thh:mm:ss, or /R file. Bare /D or /T keeps that part.\r\n/F includes read-only files. /N previews. /Q is quiet.",
	"FFIND":    "FFIND [/T\"text\"] [/S] [/B] [/C] [/V] [/A] [/P] [filespec ...]\r\n/T searches for text. /C matches case. /V shows all matching lines.\r\n/B prints filenames only. /S searches subdirectories. /A includes hidden and system entries.",
	"TREE":     "TREE [/A] [/P] [drive:][path]\r\nShow the directory tree. /A includes hidden and system directories.",
	"CDD":      "CDD [drive:][path] | CDD -\r\nChange drive and directory together. With no path, display the directory. Use - to go back.",
	"CDPATH":   "CDPATH [[+|-] directory [directory ...]]\r\nList, replace, append or remove directories searched by CD and CDD in DOS2.\r\nUse SET CDPATH= to clear the list.",
	"PUSHD":    "PUSHD [[drive:]path]\r\nSave the current drive and directory in %PUSHD%, then optionally change directory.",
	"POPD":     "POPD [/N]\r\nRestore the latest saved directory. /N discards the entry without changing directory.",
	"DEL":      "DEL [/Y] file or pattern [...]",
	"REN":      "REN file or pattern newname or pattern",
	"RNDIR":    "RNDIR [/H] [/P] source [+ source ...] newname\r\nRename directories. The new name can contain DOS wildcards.\r\n/H includes hidden directories. /P pages errors.",
	"MVDIR":    "MVDIR [/H] [/P] source [+ source ...] [destination]\r\nMove directories into an existing directory on the same drive.\r\nWith no destination, use each source drive's current directory.\r\n/H includes hidden directories. /P pages errors.",
	"MD":       "MD directory",
	"RD":       "RD empty-directory",
	"TYPE":     "TYPE file",
	"TEE":      "TEE [/A] file [file ...]\r\nCopy standard input to standard output and each file, preserving bytes.\r\n/A appends. End keyboard input with Ctrl+Z.",
	"LIST":     "LIST file (Space/Enter to continue, Esc to exit)",
	"BASIC":    "BASIC [[drive:]filename]\r\nReturn to BASIC and optionally run a program by its full filename.\r\nNamed startup requires DOS1 or standalone VSX.",
	"BLOAD":    binaryHelp,
	"IF":       "IF [NOT] ERRORLEVEL number command\r\nIF [NOT] EXIST filename [THEN] command\r\nIF [NOT] ISDIR path [THEN] command\r\nIF [NOT] left ==|EQ|EQC|NE|LT|LE|GT|GE right [THEN] command\r\nISDIR tests an exact directory path. DIREXIST is a synonym.\r\nUse double quotes or braces for spaces and empty strings in comparisons.\r\nDotted operators .AND., .OR. and .XOR. group left to right.\r\nBare AND, OR and XOR join those groups from right to left.",
	"DO":       "DO count | FOREVER | name = start TO end [BY step] | WHILE condition | UNTIL condition\r\nDO name IN [/A:attributes] files | @file | /L items\r\nPlace the body on separate batch lines and close it with ENDDO.\r\nLEAVE [levels] exits loops. ITERATE advances the innermost DO.",
	"ENDDO":    "ENDDO ends the current DO body and tests for another iteration.",
	"LEAVE":    "LEAVE [levels] exits the innermost DO loops. The default is one.",
	"ITERATE":  "ITERATE skips to the next iteration of the innermost DO.",
	"FOR":      "FOR [/A:attributes] %variable IN (items) [DO] command\r\nSeparate items with spaces or commas. @file supplies one value per line.\r\n/A filters wildcard matches by R, H, S, D or A; - excludes an attribute.\r\nUse %variable or %%variable in the command.",
	"SETLOCAL": "SETLOCAL saves the current drive and directory, shell variables and aliases in the current batch.",
	"ENDLOCAL": "ENDLOCAL restores the last SETLOCAL scope. Batch exit unwinds any remaining scopes.",
	"GOSUB":    "GOSUB label jumps to :label or to ~label in a BTM file.\r\nRETURN resumes after the call.",
	"RETURN":   "RETURN [label] resumes after GOSUB or at the specified label.",
	"QUIT":     "QUIT [status] leaves the current BAT or BTM and returns to its caller.",
	"CANCEL":   "CANCEL [status] ends the entire active batch call chain.",
	"INPUT":    "INPUT [prompt] %%name reads a line into an environment variable.\r\nEsc clears the line. Enter accepts it. Ctrl+C cancels input.",
	"INKEY":    "INKEY [prompt] %%name [flags] reads one key into a variable.\r\nAdd flags: 1 no wait, 2 discard keys after reading, 4 store a hex code.",
	"PAUSE":    "PAUSE [comment]\r\nWait for a key. DOS2 displays the comment and reads one byte if input is redirected.",
	"DELAY":    "DELAY [/M] [/B] [/F] [duration]\r\nWait in emulated seconds (default one second). /M uses milliseconds.\r\n/B ends the wait on any key. /F clears typeahead when the wait ends.\r\nCtrl+C or Esc interrupts the command.",
	"TIMER":    "TIMER [/1|/2|/3] [/Q] [/S] [ON|OFF]\r\nToggle the selected timer, or explicitly start or stop it. Default is timer 1.\r\n/S reports elapsed time and leaves the timer running. /Q suppresses output.\r\nUse @TIMER[n] in expressions.",
	"IFF":      "IFF [NOT] condition [THEN] [command]\r\nELSEIFF condition THEN [command]\r\nELSE [command]\r\nENDIFF [command]\r\nRun the first matching branch in a batch file. See HELP IF for conditions.",
	"ELSEIFF":  "ELSEIFF condition THEN [command] tests another branch of an IFF block if no branch has matched.",
	"ELSE":     "ELSE [command] switches branches in an IFF block.",
	"ENDIFF":   "ENDIFF [command] closes an IFF block.",
	"THEN":     "THEN [command] optionally introduces a command in an IFF block.",
	"ON":       "ON BREAK [command], ON ERROR [command] or ON ERRORMSG [command]\r\nBREAK handles Ctrl+C. ERROR suppresses the shell error message and takes precedence over ERRORMSG. Omit the command to clear the batch handler.",
	"SET":      "SET [name[=value]] or SET name value (empty value removes the variable)\r\nSET PROMPT ON|OFF|\"template\" (see HELP PROMPT)",
	"UNSET":    "UNSET [/Q] name [name ...]\r\nRemove environment items by name or by a * or ? pattern.\r\nAn unmatched pattern returns 2. /Q suppresses its diagnostic.",
	"ECHOS":    "ECHOS [text]\r\nWrite text to standard output without a trailing CR/LF.",
	"PROMPT":   "SET PROMPT ON uses %_CWD%. OFF uses the drive letter (%_DISK%).\r\nUse SET PROMPT \"%_CWD%>\" for a template. %_CWD% includes the directory in DOS2.\r\n%_HOSTPATH% shows the drive's host mount. SET PROMPT= restores the default.",
	"TZ":       "SET TZ=SYSTEM uses the host time zone.\r\nUse an IANA zone such as Europe/Rome,\r\na fixed offset such as UTC+05:30, or\r\nPOSIX rules such as CST6CDT,M3.2.0,M11.1.0.\r\nSET TZ= clears the saved setting and restores the launch default.\r\nEvery assignment synchronizes RTC.",
	"PATH":     "PATH [directory[;directory...] | ;]",
	"WHICH":    "WHICH command [command ...]\r\nShow the alias, internal command or program path used for each name.\r\nUse *name to skip aliases. Returns 2 if any name is unknown.",
	"HISTORY":  "HISTORY [/P]\r\nList the commands available for recall. /P pages console output in batch files.",
	"ALIAS":    "ALIAS [name[=command]] (backticks defer expansion)\r\nALIAS /R file [file ...] loads alias lists in order.\r\nEach line holds name=command or name command. A colon starts a comment.\r\nVariables and parameters are expanded when the alias runs.",
	"UNALIAS":  "UNALIAS name [name ...] or UNALIAS *",
	"SELECT":   "SELECT COPY|MOVE|DEL [/Y] (file or mask [...]) [destination]",
	"VER":      "VER (show DOS2 kernel and command processor versions)",
	"MODE":     modeUsage,
	"COLOR":    colorUsage,

	"SWITCH":    "SWITCH value\r\nIn a batch file, run the first matching CASE, or DEFAULT if present. Close with ENDSWITCH.",
	"CASE":      "CASE value [.OR. value ...]\r\nCompare text without regard to case. Unquoted decimal numbers compare numerically.",
	"DEFAULT":   "DEFAULT introduces the fallback branch of a SWITCH block.",
	"ENDSWITCH": "ENDSWITCH closes a SWITCH block.",
}

func dosFileOptions(args []string, allowed string) ([]string, map[string]bool, error) {
	flags := map[string]bool{}
	var words []string
	for _, arg := range args {
		if arg == "" {
			return nil, nil, localize.New("Empty path")
		}
		if strings.HasPrefix(arg, "/") && len(arg) == 2 {
			switchName := strings.ToUpper(arg[1:])
			if !strings.Contains(allowed, switchName) {
				return nil, nil, localize.Errorf("Unknown option %s", arg)
			}
			flags[switchName] = true
		} else {
			words = append(words, arg)
		}
	}
	return words, flags, nil
}

// Nextor syntax also allows options attached to a filename. Quoted names
// keep a literal slash and following letter.
func splitDOSOptionWords(tail, allowed string) ([]string, error) {
	var words []string
	for tail != "" {
		word, rest, err := nextDOSWord(tail)
		if err != nil {
			return nil, err
		}
		if word == "" {
			break
		}
		tail = rest
		end := len(word)
		for end > 2 && word[end-2] == '/' && strings.Contains(allowed, strings.ToUpper(word[end-1:end])) {
			end -= 2
		}
		words = append(words, strings.ReplaceAll(word[:end], "\"", ""))
		for at := end; at < len(word); at += 2 {
			words = append(words, word[at:at+2])
		}
	}
	return words, nil
}

func dosFileCount(language string, count int, singular, plural string) string {
	if count == 1 {
		return localize.Format(language, singular, count)
	}
	return localize.Format(language, plural, count)
}

func (d *dosShell) confirm(prompt string, done func(byte) msx.TrapDisposition) msx.TrapDisposition {
	var read func() msx.TrapDisposition
	read = func() msx.TrapDisposition {
		return d.ReadKey(func(key byte) msx.TrapDisposition {
			switch key {
			case 'y', 'Y':
				return d.consoleMessage("Y\r\n", func() msx.TrapDisposition { return done('Y') })
			case 'n', 'N', 13:
				return d.consoleMessage("N\r\n", func() msx.TrapDisposition { return done('N') })
			case 3, 0x1b:
				d.stopCommandSequence()
				return d.consoleMessage("^C\r\n", func() msx.TrapDisposition { return done(key) })
			default:
				return read()
			}
		})
	}
	return d.consoleMessage(prompt+" [y/N] ", read)
}

func (d *dosShell) directory(view dosFileView, name string, args []string) msx.TrapDisposition {
	words, flags, order, err := dosDirectoryOptions(args, "ABPWS")
	if err != nil {
		return d.commandError(err)
	}
	format, err := newDOSDirectoryFormat(d.Columns(), flags, name == "DIRB", d.lookupVariable)
	if err != nil {
		return d.commandError(err)
	}
	format.cpm = d.Compatibility() == "CPM22"
	view = view.snapshotDirectories()
	if flags["S"] {
		return d.recursiveDirectory(view, words, format, order)
	}
	var text string
	var status byte
	return d.AwaitHostIO(func() {
		text, status, err = directoryListing(view, words, format, order)
	}, func() msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		return d.builtinOutput(text, flags["P"], func() msx.TrapDisposition {
			return d.completeCommand(status)
		})
	})
}

func (d *dosShell) deleteFiles(view dosFileView, args []string) msx.TrapDisposition {
	summary := func(count int) string {
		return dosFileCount(string(d.codec.Locale()), count, "%d file deleted\r\n", "%d files deleted\r\n")
	}
	words, flags, err := dosFileOptions(args, "Y")
	if err != nil {
		return d.commandError(err)
	}
	if len(words) == 0 {
		return d.commandError(errors.New(dosFileHelp["DEL"]))
	}
	view = view.snapshotDirectories()
	return awaitDOSFileIO(d, func() ([]dosEntry, error) {
		view.rememberMedia()
		return view.fileSources(words, false)
	}, func(files []dosEntry, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		remove := func() msx.TrapDisposition {
			count := 0
			var run func() msx.TrapDisposition
			run = func() msx.TrapDisposition {
				if count == len(files) {
					return d.commandResult(summary(count), dosSuccess)
				}
				return d.PollBreak(true, func(key byte) msx.TrapDisposition {
					if key != 0 {
						d.stopCommandSequence()
						return d.builtinOutput(d.text("Delete cancelled\r\n")+summary(count), false, func() msx.TrapDisposition {
							return d.handleKeyboardBreak(key, nil, func() msx.TrapDisposition { return d.completeCommand(dosFailure) })
						})
					}
					entry := files[count]
					var descriptionErr error
					return d.awaitFileChange(func() error {
						if err := view.checkMedia(entry.location.drive); err != nil {
							return err
						}
						info, exists, err := view.fileInfo(entry.location)
						if err != nil {
							return err
						}
						if !exists || !sameFileVersion(info, entry.info) {
							return localize.New("file changed before deletion")
						}
						if err := view.eraseFile(entry.location); err != nil {
							return err
						}
						descriptionErr = view.removeDescription(entry.location)
						return nil
					}, func(err error) msx.TrapDisposition {
						if err != nil {
							return d.commandFailure(fmt.Sprintf("%s: %s\r\n", entry.location, d.errorText(err)) + summary(count))
						}
						count++
						if descriptionErr != nil {
							return d.commandFailure(d.format("%s: description: %s\r\n", entry.location, d.errorText(descriptionErr)) + summary(count))
						}
						return run()
					})
				})
			}
			return run()
		}
		confirm := len(words) > 1 || strings.ContainsAny(words[0], "*?")
		if d.DOS2() && d.batch != nil && len(words) == 1 {
			_, name, _ := view.resolve(words[0]) // fileSources has resolved the same path.
			mask := path.Base(name)
			confirm = mask == "*" || mask == "*.*"
		}
		if !flags["Y"] && confirm {
			return d.confirm(d.format("Delete %d file(s)?", len(files)), func(answer byte) msx.TrapDisposition {
				if answer == 'Y' {
					return remove()
				}
				return d.handleKeyboardBreak(answer, nil, func() msx.TrapDisposition { return d.completeCommand(dosFailure) })
			})
		}
		return remove()
	})
}

func (d dosFileView) eraseFile(p dosLocation) error {
	if err := d.files.CheckPathOpen(d.ctx, p.drive, p.name); err != nil {
		return err
	}
	return d.files.Remove(d.ctx, p.drive, p.name, false)
}

func (d *dosShell) makeDirectory(name string) msx.TrapDisposition {
	view := d.fileView()
	drive, path, err := view.resolvePath(name, true)
	if err != nil {
		return d.commandError(err)
	}
	return d.awaitFileChange(func() error {
		return view.files.Mkdir(view.ctx, drive, path, 0o777)
	}, d.finishFileChange)
}

func (d *dosShell) finishFileChange(err error) msx.TrapDisposition {
	if err != nil {
		return d.commandError(err)
	}
	return d.completeCommand(dosSuccess)
}

func (d *dosShell) removeDirectory(args []string) msx.TrapDisposition {
	if len(args) != 1 || args[0] == "" {
		return d.commandError(errors.New(dosFileHelp["RD"]))
	}
	view := d.fileView()
	drive, name, err := view.resolvePath(args[0], true)
	if err != nil {
		return d.commandError(err)
	}
	directory := dosLocation{drive, name}
	if view.excludes(directory) {
		return d.commandError(fs.ErrNotExist)
	}
	return d.awaitFileChange(func() error {
		if err := view.files.Remove(view.ctx, drive, name, true); err != nil {
			return err
		}
		if err := view.removeDescription(directory); err != nil {
			return localize.Errorf("%s removed, description: %w", directory, err)
		}
		return nil
	}, d.finishFileChange)
}

type dosRename struct {
	source dosEntry
	target dosLocation
}

func (d *dosShell) renameFiles(args []string) msx.TrapDisposition {
	summary := func(count int) string {
		return dosFileCount(string(d.codec.Locale()), count, "%d file renamed\r\n", "%d files renamed\r\n")
	}
	if len(args) != 2 || args[0] == "" || args[1] == "" {
		return d.commandError(errors.New(dosFileHelp["REN"]))
	}
	view := d.fileView().snapshotDirectories()
	return awaitDOSFileIO(d, func() ([]dosRename, error) {
		view.rememberMedia()
		return planDOSRename(view, args)
	}, func(plan []dosRename, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		var next func(int) msx.TrapDisposition
		next = func(i int) msx.TrapDisposition {
			if i == len(plan) {
				return d.commandResult(summary(i), dosSuccess)
			}
			item := plan[i]
			source, target := item.source.location, item.target
			var descriptionErr error
			return d.awaitFileChange(func() error {
				if err := view.checkMedia(source.drive); err != nil {
					return err
				}
				if err := view.files.CheckFileVersion(view.ctx, source.drive, source.name, item.source.info); err != nil {
					return err
				}
				if err := view.files.CheckPathOpen(view.ctx, source.drive, source.name); err != nil {
					return err
				}
				if err := view.files.Rename(view.ctx, source.drive, source.name, target.name); err != nil {
					return err
				}
				descriptionErr = view.transferDescription(source, target, true)
				return nil
			}, func(err error) msx.TrapDisposition {
				if err != nil {
					return d.commandFailure(fmt.Sprintf("%s => %s: %s\r\n", source, target, d.errorText(err)) + summary(i))
				}
				if descriptionErr != nil {
					return d.commandFailure(d.format("%s => %s: description: %s\r\n", source, target, d.errorText(descriptionErr)) + summary(i+1))
				}
				return next(i + 1)
			})
		}
		return next(0)
	})
}

func planDOSRename(view dosFileView, args []string) ([]dosRename, error) {
	entries, err := view.selectFiles(args[0], false, false)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, localize.Errorf("%s: no matching files", args[0])
	}
	filtered := entries[:0]
	for _, entry := range entries {
		if entry.info.IsDir() && strings.ContainsAny(args[0], "*?") {
			continue
		}
		filtered = append(filtered, entry)
	}
	if len(filtered) == 0 {
		return nil, localize.Errorf("%s: no matching files", args[0])
	}
	if len(filtered) > 1 && !strings.ContainsAny(args[1], "*?") {
		return nil, localize.New("Several files need a destination pattern")
	}
	target := args[1]
	if strings.ContainsAny(target, "*?") && strings.ContainsAny(target, ":/\\") {
		return nil, localize.New("A rename pattern must be a filename")
	}

	plan := make([]dosRename, 0, len(filtered))
	used := map[dosLocation]bool{}
	for _, entry := range filtered {
		from := entry.location
		dest := dosLocation{from.drive, ""}
		if !strings.ContainsAny(target, ":/\\") {
			leaf := target
			if strings.ContainsAny(target, "*?") {
				leaf = dosRenameName(path.Base(from.name), target)
			}
			dest.name = path.Join(path.Dir(from.name), leaf)
		} else {
			name := target
			if !strings.Contains(name, ":") {
				name = fmt.Sprintf("%c:%s", 'A'+from.drive, name)
			}
			dest.drive, dest.name, err = view.resolve(name)
			if err != nil {
				return nil, err
			}
		}
		if dest.drive != from.drive {
			return nil, diskfs.ErrCrossDevice
		}
		key := dest.folded()
		if used[key] {
			return nil, localize.Errorf("%s: several sources have the same destination", dest)
		}
		used[key] = true
		if from.drive == dest.drive && strings.EqualFold(from.name, dest.name) {
			continue
		}
		if _, exists, err := view.fileInfo(dest); err != nil || exists {
			if err == nil {
				err = localize.New("destination already exists")
			}
			return nil, localize.Errorf("%s: %w", dest, err)
		}
		plan = append(plan, dosRename{entry, dest})
	}
	return plan, nil
}

func dosRenameName(source, pattern string) string {
	apply := func(src, spec string) string {
		var result strings.Builder
		remaining := []rune(src)
		for _, c := range spec {
			if c == '*' {
				result.WriteString(string(remaining))
				remaining = nil
			} else if c != '?' {
				result.WriteRune(c)
			} else if len(remaining) != 0 {
				result.WriteRune(remaining[0])
			}
			if len(remaining) != 0 {
				remaining = remaining[1:]
			}
		}
		return result.String()
	}
	base, ext, _ := strings.Cut(source, ".")
	newBase, newExt, _ := strings.Cut(pattern, ".")
	name := apply(base, newBase)
	if ext := apply(ext, newExt); ext != "" {
		name += "." + ext
	}
	return name
}
