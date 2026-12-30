pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Dialogs
import QtQuick.Layouts
import VSXNova

ApplicationWindow {
    id: window

    required property Machine backend
    required property string profileID
    signal stopped()
    signal mediaProfileChanged()

    objectName: "sessionWindow"
    transientParent: null
    width: 400
    height: 300
    minimumWidth: Math.min(400, initialSize.width)
    minimumHeight: Math.min(300, initialSize.height)
    title: backend.title ? backend.title + " — VSXNova" : "VSXNova"
    font.pixelSize: 14
    visible: backend.running && sizeReady

    property var media: ({})
    property bool mediaPending: false
    property var mediaDone: null
    property size initialSize: Qt.size(400, 300)
    property size lastNormalSize: Qt.size(0, 0)
    property bool sizeReady: false
    property bool wasMaximized: false
    readonly property bool fullscreen: visibility === Window.FullScreen

    Component.onCompleted: {
        media = backend.media("list", "", 0, "", false, 0, false)
        sizeWindow()
    }
    Component.onDestruction: desktop.releaseSession(backend)

    onClosing: close => {
        if (backend.running) {
            close.accepted = false
            page.requestPowerOff()
        }
    }
    onVisibleChanged: {
        if (visible)
            Qt.callLater(() => { if (window.visible) window.showScreen() })
        else
            midiPanel.close()
    }
    onWidthChanged: scheduleSizeSave()
    onHeightChanged: scheduleSizeSave()

    function sizeWindow() {
        const available = desktop.availableWindowSize(window)
        // Leave room for window decorations even on a small work area.
        const maxWidth = Math.max(4, available.width - 24)
        const maxHeight = Math.max(3, available.height - 48)
        const saved = desktop.windowSize(profileID)
        if (saved.width > 0 && saved.height > 0) {
            const fits = saved.width <= available.width && saved.height <= available.height
            const scale = fits ? 1 : Math.min(maxWidth / saved.width, maxHeight / saved.height)
            initialSize = Qt.size(Math.max(1, Math.floor(saved.width * scale)),
                                  Math.max(1, Math.floor(saved.height * scale)))
        } else {
            const chrome = page.windowChromeHeight
            const target = Math.min(720, Math.max(300, Math.floor(maxHeight * 0.68) - chrome))
            const scale = Math.max(1, Math.floor(Math.min(maxWidth / 4, (maxHeight - chrome) / 3, target / 3)))
            initialSize = Qt.size(4 * scale, 3 * scale + chrome)
        }
        width = initialSize.width
        height = initialSize.height
        lastNormalSize = initialSize
        sizeReady = true
    }

    function scheduleSizeSave() {
        if (sizeReady && visible && visibility === Window.Windowed)
            saveTimer.restart()
    }

    function rememberSize() {
        if (!sizeReady || !visible || visibility !== Window.Windowed)
            return
        if (width === lastNormalSize.width && height === lastNormalSize.height)
            return
        lastNormalSize = Qt.size(width, height)
        desktop.saveWindowSize(profileID, lastNormalSize)
    }

    function stop() {
        rememberSize()
        backend.stop()
    }

    function showScreen() {
        if (visibility === Window.Minimized)
            showNormal()
        raise()
        requestActivate()
        restoreFocus()
    }

    function finishMediaChange(result) {
        const done = mediaDone
        mediaDone = null
        mediaPending = false
        if (result.DiskFilesOpen)
            result = Object.assign({}, result, {Error: qsTranslate("DriveButton", "Close open files before changing the disk.")})
        media = result
        if (media.ProfileSaved)
            mediaProfileChanged()
        if (done)
            done(result)
    }

    function changeMedia(action, device, source, writable, done = null, partition = 0, remember = false) {
        if (mediaPending) {
            if (done)
                done({Error: qsTr("Wait for the current media change to finish.")})
            return
        }
        mediaDone = done
        const result = backend.media(action, device.Kind, device.Index, source, writable, partition, remember)
        if (result.Pending)
            mediaPending = true
        else
            finishMediaChange(result)
    }

    function mediaAction(action, device, source) {
        if (mediaPending && action !== "open-folder")
            return
        switch (action) {
        case "open-folder":
            const opened = Qt.openUrlExternally(backend.folderUrl(device.Path))
            media = Object.assign({}, media, { Error: opened ? "" : qsTranslate("Main", "Could not open the disk folder.") })
            break
        case "pick-folder":
            folderPicker.device = device
            if (device.Path)
                folderPicker.currentFolder = device.Source === "folder" ? backend.folderUrl(device.Path)
                                                                      : backend.containingFolderUrl(device.Path)
            folderPicker.open()
            return
        case "drop":
            if (device.Kind === "logical") {
                chooseDiskVolume(device, source, !device.ReadOnly)
                return
            }
            confirmMediaChange("insert", device, source, device.Kind !== "cassette" && device.Kind !== "cartridge")
            return
        case "create": {
            floppyCreator.device = device
            const result = profileID ? desktop.desktop("machine-floppy-default", profileID, "floppy-" + (device.Index + 1), "") : ({})
            if (result.Error) {
                media = Object.assign({}, media, { Error: result.Error })
                break
            }
            floppyCreator.initialFolder = result.Folder ? backend.folderUrl(result.Folder) : backend.containingFolderUrl(device.Path)
            floppyCreator.floppyPath = result.FloppyPath || ""
            floppyCreator.open()
            return
        }
        case "pick":
        case "pick-protected":
            pickMedia(device, device.Kind !== "cassette" && device.Kind !== "cartridge" && action !== "pick-protected")
            return
        case "insert":
        case "eject":
        case "current-directory":
            confirmMediaChange(action, device, source, false)
            return
        default:
            changeMedia(action, device, "", false)
        }
        restoreFocus()
    }

    function confirmMediaChange(action, device, source, writable, partition = 0) {
        if (!media.CanPersist && !device.Restart) {
            changeMedia(action, device, source, writable, null, partition)
            restoreFocus()
            return
        }
        mediaChange.device = device
        mediaChange.action = action
        mediaChange.source = source
        mediaChange.writable = writable
        mediaChange.partition = partition
        saveMediaProfile.checked = false
        mediaChange.open()
    }

    function pickMedia(device, writable) {
        mediaPicker.device = device
        mediaPicker.writable = writable
        if (device.Path)
            mediaPicker.currentFolder = backend.containingFolderUrl(device.Path)
        mediaPicker.open()
    }

    function chooseDiskVolume(device, source, writable) {
        changeMedia("inspect-image", device, source, writable, result => {
            if (result.Error)
                return
            const partitions = result.Partitions || []
            if (partitions.length === 1 && !partitions[0].Error) {
                confirmMediaChange("insert-image", device, source, writable, partitions[0].Number)
                return
            }
            diskVolumePicker.device = device
            diskVolumePicker.source = source
            diskVolumePicker.writable = writable
            diskVolumePicker.imagePath = backend.localPath(source)
            diskVolumePicker.partitions = partitions
            const previous = diskVolumePicker.imagePath === device.Path ? (device.Partition || 0) : 0
            const selected = partitions.findIndex(part => !part.Error && part.Number === previous)
            diskVolumePicker.selectedIndex = selected >= 0 ? selected : partitions.findIndex(part => !part.Error)
            diskVolumePicker.open()
        })
    }
    Timer {
        id: saveTimer
        interval: 180
        onTriggered: window.rememberSize()
    }

    Timer {
        interval: 50
        repeat: true
        running: window.mediaPending && window.backend.running
        onTriggered: {
            const result = window.backend.media("result", "", 0, "", false, 0, false)
            if (!result.Pending)
                window.finishMediaChange(result)
        }
    }

    Connections {
        target: window.backend
        function onSessionChanged() {
            if (!window.backend.running) {
                if (window.mediaPending)
                    window.finishMediaChange({Error: qsTr("The machine stopped during the media change.")})
                mediaChange.close()
                mediaPicker.close()
                folderPicker.close()
                diskVolumePicker.close()
                floppyCreator.close()
                Qt.callLater(() => window.stopped())
            }
        }
    }

    ConfirmationDialog {
        id: mediaChange
        objectName: "confirmMediaChange"
        property var device: ({})
        property string action: ""
        property url source: ""
        property bool writable: false
        property double partition: 0
        anchors.centerIn: Overlay.overlay
        width: Math.min(410, window.width - 24)
        closePolicy: Popup.CloseOnEscape
        title: action === "eject" ? qsTr("Eject device") : qsTr("Change device")
        standardButtons: Dialog.Ok | Dialog.Cancel
        onOpened: standardButton(Dialog.Cancel).forceActiveFocus()
        onAccepted: window.changeMedia(action, device, source, writable, null, partition, saveMediaProfile.checked)
        onClosed: window.restoreFocus()

        Label {
            Layout.fillWidth: true
            wrapMode: Text.Wrap
            Layout.minimumWidth: 0
            textFormat: Text.PlainText
            text: {
                if (mediaChange.action === "current-directory")
                    return qsTranslate("MachineFields", "Current directory")
                const path = window.backend.localPath(mediaChange.source) || mediaChange.device.Path || ""
                return path || mediaChange.device.Label || ""
            }
        }
        Label {
            Layout.fillWidth: true
            visible: !!mediaChange.device.Restart
            wrapMode: Text.Wrap
            Layout.minimumWidth: 0
            text: mediaChange.action === "eject" ? qsTr("Ejecting this device will restart the machine. Eject it?")
                                                  : qsTr("Changing this device will restart the machine. Change it?")
        }
        CheckBox {
            id: saveMediaProfile
            Layout.fillWidth: true
            objectName: "saveMediaProfile"
            visible: !!window.media.CanPersist
            text: qsTr("Save in machine profile")
        }
    }

    FileDialog {
        id: mediaPicker
        parentWindow: window
        property var device: ({})
        property bool writable: false
        readonly property bool cassette: device.Kind === "cassette"
        readonly property bool cartridge: device.Kind === "cartridge"
        readonly property bool volume: device.Kind === "volume" || device.Kind === "logical"
        title: cartridge ? qsTranslate("DriveButton", "Choose cartridge…")
                        : cassette ? qsTranslate("Main", "Insert cassette")
                        : writable ? qsTranslate("DriveButton", "Insert image…")
                                   : qsTranslate("DriveButton", "Insert write-protected image…")
        nameFilters: [cartridge ? qsTr("Cartridge images (*.rom *.ROM *.bin *.BIN)")
                      : cassette ? qsTranslate("Main", "Cassette images (*.cas)") :
                      (writable || volume ? qsTranslate("Main", "Disk images (*.dsk *.img *.ima)")
                                : qsTranslate("Main", "Disk images (*.dsk *.img *.ima *.xsa)")),
                      qsTranslate("Main", "All files (*)")]
        onAccepted: {
            if (device.Kind === "logical")
                window.chooseDiskVolume(device, selectedFile, writable)
            else
                window.confirmMediaChange("insert", device, selectedFile, writable)
            window.restoreFocus()
        }
        onRejected: window.restoreFocus()
    }

    FolderDialog {
        id: folderPicker
        parentWindow: window
        property var device: ({})
        title: qsTranslate("MachineSettings", "Choose folder…")
        onAccepted: {
            window.confirmMediaChange("insert-folder", device, selectedFolder, true)
            window.restoreFocus()
        }
        onRejected: window.restoreFocus()
    }

    DiskVolumePicker {
        id: diskVolumePicker
        objectName: "sessionPartitionPicker"
        width: Math.min(window.width - 24, 440)
        property var device: ({})
        property url source: ""
        property bool writable: false
        onPartitionChosen: number => window.confirmMediaChange("insert-image", device, source, writable, number)
        onClosed: window.restoreFocus()
    }

    DiskImageCreator {
        id: floppyCreator
        transientParent: window
        property var device: ({})
        hardAllowed: false
        localPath: url => window.backend.localPath(url)
        fileUrl: path => window.backend.folderUrl(path)
        canSaveToProfile: !!window.media.CanPersist
        createImage: (path, plan, done, remember) =>
            window.changeMedia("create", device, window.backend.folderUrl(path), true, done, 0, remember)
        onVisibleChanged: {
            if (!visible)
                window.restoreFocus()
        }
    }

    function restoreFocus() {
        page.restoreFocus()
    }

    function exitFullscreen() {
        if (wasMaximized)
            showMaximized()
        else
            showNormal()
    }

    SessionPage {
        id: page
        anchors.fill: parent
        backend: window.backend
        fullscreen: window.fullscreen
        windowActive: window.active
        media: window.media
        mediaPending: window.mediaPending
        mediaPickerOpen: mediaPicker.visible || folderPicker.visible || mediaChange.visible || diskVolumePicker.visible || floppyCreator.visible

        onPowerOffRequested: window.stop()

        onMediaAction: (action, device, source) => window.mediaAction(action, device, source)
        onMidiRequested: midiPanel.open()
        onRecordingRequested: {
            window.backend.toggleRecording(window)
            window.restoreFocus()
        }
        onFullscreenRequested: {
            if (window.fullscreen) {
                window.exitFullscreen()
            } else {
                window.rememberSize()
                window.wasMaximized = window.visibility === Window.Maximized
                window.showFullScreen()
            }
        }
    }

    SynthesizerWindow {
        id: midiPanel
        backend: window.backend
    }
}
