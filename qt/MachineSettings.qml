pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Dialogs
import QtQuick.Layouts
import VSXNova 1.0
import "ControlColors.js" as ControlColors

Window {
    id: editor
    objectName: "machineSettings"
    required property var fields
    required property var soundFonts
    required property var ethernetForwards
    required property int maxSoundFonts
    required property int maxBankOffset
    required property var groups
    required property string machineName
    required property bool creating
    required property bool activeProfile
    required property var saveField
    required property var resolveCompatibility
    required property var saveDrive
    required property var diskImageAction
    required property var cancelDiskRead
    required property var saveMachine
    required property var cancelMachine
    required property var localPath
    required property var backend

    width: 850
    height: 650
    minimumWidth: 650
    minimumHeight: 460
    modality: Qt.WindowModal
    title: creating ? qsTr("New machine") : qsTr("Configure %1").arg(machineName)
    color: colors.window

    property string section: "system"
    property string driveKey: ""
    property string error: ""
    property bool machineNameEdited: false
    property var pendingText: ({})
    property bool natSettingsExpanded: false
    property int soundTab: 0
    property var collapsedSoundDevices: ({})
    property int machineTab: 0
    property int networkTab: 0
    readonly property bool synthesizerSelected: section === "sound" && soundTab === 1
    readonly property bool soundEnabled: value("mute") !== "on"
    readonly property bool networkAdvanced: section === "network" && networkTab === 1
    readonly property bool serialReceiveEnabled: !!value("adapter") && value("adapter") !== "off"
    readonly property bool natSelected: section === "network" && !networkAdvanced && value("ethernet-connection") === "user"
    readonly property var fieldsByKey: {
        const byKey = {}
        for (const field of fields)
            byKey[field.Key] = field
        return byKey
    }
    readonly property var driveRows: {
        const mode = value("disks")
        if (mode === "vsx") {
            const rows = Array.from("abcdefgh", letter => ({ key: "drive-" + letter, label: letter.toUpperCase() + ":" }))
            return rows.filter(row => driveConfigured(row.key))
        }
        if (mode !== "images")
            return []
        const rows = []
        if (fieldsByKey["floppy-1"]) {
            rows.push({ key: "floppy-1", label: qsTr("Floppy %1").arg(0) },
                      { key: "floppy-2", label: qsTr("Floppy %1").arg(1) })
        }
        if (fieldsByKey["ide-1"]) {
            rows.push({ key: "ide-1", label: qsTr("IDE %1").arg(0) },
                      { key: "ide-2", label: qsTr("IDE %1").arg(1) })
        }
        return rows
    }
    readonly property bool logicalDrives: value("disks") === "vsx"
    readonly property string selectedDriveKey: driveRows.some(row => row.key === driveKey)
        ? driveKey : (driveRows[0]?.key || "")
    readonly property string nextDriveKey: Array.from("abcdefgh", letter => "drive-" + letter)
        .find(key => !driveConfigured(key)) || ""
    readonly property var sectionFields: fields.filter(field =>
        section !== "sound"
        && !(section === "system" && machineTab === 1)
        && field.Group === (networkAdvanced ? "network-advanced" : section)
        && field.Key !== "port-1" && field.Key !== "port-2"
        && !field.Key.startsWith("ethernet-user-")
        && !field.Key.startsWith("drive-")
        && !driveRows.some(row => ownsDriveField(row.key, field.Key)))
    readonly property var synthesizerFields: fields.filter(field => field.Group === "synthesizer"
        && !["midi-gain-db", "midi-muted", "midi-reverb", "midi-chorus", "midi-polyphony", "midi-interpolation"].includes(field.Key)
        && !field.Key.startsWith("reverb-") && !field.Key.startsWith("chorus-"))

    SystemPalette { id: colors }

    function ownsDriveField(key, fieldKey) {
        return fieldKey === key || fieldKey.startsWith(key + "-")
    }

    function isEthernetField(key) {
        return key === "ethernet" || key.startsWith("ethernet-") || key === "gr8net-rom"
    }

    function isCassetteField(key) {
        return key === "cassette-deck" || key === "tape"
    }

    function value(key) {
        return fieldsByKey[key]?.Value || ""
    }

    function label(key) {
        const field = fieldsByKey[key]
        const choice = field?.Choices?.find(entry => entry.Value === field.Value)
        return choice ? qsTranslate("MachineFields", choice.Label) : field?.Value || ""
    }

    function driveConfigured(key) {
        return value(key) !== "" || ["cwd", "empty"].includes(value(key + "-type")) || !!value(key + "-controller")
    }

    function driveKind(key) {
        if (value(key + "-type") === "cwd")
            return "cwd"
        if (!value(key))
            return "empty"
        return logicalDrives && value(key + "-type") !== "image" ? "folder" : "image"
    }

    function driveKindLabel(kind) {
        switch (kind) {
        case "cwd": return qsTranslate("MachineFields", "Current directory")
        case "folder": return qsTr("Folder")
        case "image": return qsTr("Image")
        default: return qsTr("Empty")
        }
    }

    function driveMedium(key) {
        if (value(key + "-type") === "cwd")
            return qsTranslate("MachineFields", "Current directory")
        const path = value(key)
        return path ? path.split(/[\\/]/).filter(Boolean).pop() || path : qsTr("Empty")
    }

    function connection(key) {
        if (!logicalDrives) {
            if (key.startsWith("floppy-"))
                return qsTranslate("MachineFields", "Floppy")
            return value("controller") === "sunrise" ? "Sunrise IDE" : "IDE"
        }
        if (value(key + "-type") !== "image")
            return driveKind(key) === "empty" ? "—" : qsTr("Folder")
        const partition = value(key + "-partition")
        const controller = value(key + "-controller")
        const port = value(key + "-port")
        const media = partition && partition !== "0" ? qsTr("Partition %1").arg(partition) : qsTr("Image")
        if (!controller)
            return media
        const bus = controller === "sunrise" ? "Sunrise" : label(key + "-bus")
        return media + " · " + (port === "" ? bus : qsTr("%1 port %2").arg(bus).arg(port))
    }

    function access(key) {
        if (driveKind(key) === "empty")
            return "—"
        return value(key + "-write") === "off" ? qsTr("Read-only") : qsTr("Read/write")
    }

    onMachineNameChanged: {
        if (visible && creating && !machineNameEdited && machineName)
            nameInput.text = machineName
    }

    function openDraft() {
        machineNameEdited = false
        pendingText = ({})
        natSettingsExpanded = false
        soundTab = 0
        collapsedSoundDevices = ({})
        machineTab = 0
        networkTab = 0
        selectSection("system")
        error = ""
        soundFontSettings.currentIndex = 0
        nameInput.text = machineName
        show()
        if (creating) {
            nameInput.forceActiveFocus()
            nameInput.selectAll()
        }
    }

    function selectSection(key) {
        if (!flushText())
            return
        if (key !== "input")
            inputPorts.stopTest()
        section = key
        driveKey = ""
        form.contentItem.contentY = 0
    }

    function clearPendingText(key) {
        const remaining = Object.assign({}, pendingText)
        delete remaining[key]
        pendingText = remaining
    }

    function reportSettingsError(message, owner = editor) {
        error = message || ""
        if (error) {
            settingsError.transientParent = owner
            settingsError.open()
        }
        return !!error
    }

    function flushText() {
        for (const key of Object.keys(pendingText)) {
            const result = saveField(key, pendingText[key])
            if (reportSettingsError(result.Error))
                return false
            clearPendingText(key)
            if (result.Compatibility) {
                showCompatibility(result.Compatibility)
                return false
            }
        }
        return true
    }

    function changeField(key, value, deviceName = "") {
        if (!flushText())
            return false
        if (fieldsByKey[key]?.Group === "sound" && collapsedSoundDevices[key])
            setSoundDeviceCollapsed(key, false)
        const result = saveField(key, value, deviceName)
        if (reportSettingsError(result.Error))
            return false
        if (result.Compatibility) {
            showCompatibility(result.Compatibility)
            return false
        }
        return true
    }

    function setSoundDeviceCollapsed(key, collapsed) {
        const next = Object.assign({}, collapsedSoundDevices)
        next[key] = collapsed
        collapsedSoundDevices = next
    }

    function showCompatibility(options, retrySave = false) {
        compatibilityDialog.retrySave = retrySave
        compatibilityDialog.options = options
        compatibilityDialog.selected = 0
        compatibilityDialog.problem = ""
        compatibilityDialog.open()
    }

    function compatibilityLabel(change) {
        if (change.Key === "rom-directory")
            return qsTr("ROM folder for all machines")
        const rawDisk = /^(ide|floppy)-([12])$/.exec(change.Key)
        if (rawDisk)
            return rawDisk[1] === "ide" ? qsTr("IDE %1").arg(Number(rawDisk[2]) - 1)
                                       : qsTr("Floppy %1").arg(Number(rawDisk[2]) - 1)
        const drive = /^drive-([a-h])(-controller)?$/.exec(change.Key)
        if (drive) {
            const letter = drive[1].toUpperCase() + ":"
            return drive[2] ? qsTr("Controller for %1").arg(letter) : qsTr("Drive %1").arg(letter)
        }
        return qsTranslate("MachineFields", change.Label)
    }

    function accept() {
        if (!nameInput.text.trim() || !flushText())
            return
        const result = saveMachine(nameInput.text)
        if (result.Compatibility)
            showCompatibility(result.Compatibility, true)
        else if (!reportSettingsError(result.Error))
            close()
    }

    function browse(key, kind) {
        if (!flushText())
            return
        if (kind === "collection") {
            const result = backend.desktop("machine-draft-rom-field", key, "", "")
            if (!reportSettingsError(result.Error))
                showCompatibility(result.Compatibility)
            return
        }
        const field = fieldsByKey[key]
        const path = value(key) || field?.BrowseFrom || ""
        const filters = field?.BrowseFrom ? [qsTr("ROM files (*.rom *.ROM *.bin *.BIN)"), qsTr("All files (*)")] : []
        pickPath(path, kind, qsTranslate("MachineFields", field?.Label || ""),
                 selected => editor.changeField(key, selected), filters)
    }

    function pickPath(path, kind, title, apply, filters = [], owner = editor) {
        const result = backend.desktop("machine-draft-browse", path, "", "")
        if (reportSettingsError(result.Error, owner))
            return
        const component = kind === "folder" ? folderPicker : filePicker
        // Qt applies the initial folder the first time a dialog opens.
        const options = {
            objectName: "machinePathPicker",
            parentWindow: owner,
            title: title,
            currentFolder: backend.folderUrl(result.Folder)
        }
        if (kind === "file" && filters.length)
            options.nameFilters = filters
        const picker = component.createObject(editor.contentItem, options)
        picker.accepted.connect(() => {
            const selected = kind === "folder" ? picker.selectedFolder : picker.selectedFile
            apply(editor.localPath(selected))
            picker.destroy()
        })
        picker.rejected.connect(() => picker.destroy())
        picker.open()
    }

    function changeDrive(key, path, source) {
        if (!flushText())
            return
        const result = saveDrive(key, path, source)
        if (reportSettingsError(result.Error))
            return
        driveKey = key
        if (result.Compatibility)
            showCompatibility(result.Compatibility)
    }

    function openDriveEditor(key, kind, adding, imageAction = "") {
        if (!key || !flushText())
            return
        driveEditor.diskKey = key
        driveEditor.kind = kind
        driveEditor.adding = adding
        driveEditor.problem = ""
        const sameKind = kind === driveKind(key)
        drivePath.text = sameKind ? value(key) : ""
        driveWritable.checked = !sameKind || value(key + "-write") !== "off"
        driveEditor.partition = Number(value(key + "-partition")) || 0
        driveController.currentIndex = Math.max(0, driveController.indexOfValue(value(key + "-controller")))
        driveBus.currentIndex = Math.max(0, driveBus.indexOfValue(value(key + "-bus")))
        drivePort.currentIndex = Math.max(0, drivePort.indexOfValue(value(key + "-port")))
        if (imageAction === "create") {
            const result = backend.desktop("machine-draft-disk-defaults", key, nameInput.text.trim(), "")
            if (reportSettingsError(result.Error))
                return
            imageCreator.diskKey = key
            imageCreator.initialFolder = backend.folderUrl(result.Folder)
            imageCreator.floppyPath = result.FloppyPath
            imageCreator.hardPath = result.HardPath
            imageCreator.maxSizeMiB = result.MaxSizeMiB
            imageCreator.open()
        } else {
            driveEditor.open()
            if (imageAction === "open")
                driveEditor.browseMedium()
        }
    }

    function showDriveModes(button, key, adding) {
        if (!flushText())
            return
        driveModes.diskKey = key
        driveModes.adding = adding
        driveModes.popup(button, 0, button.height)
    }

    function diskFormats(key) {
        const formats = [{value: 12, label: "FAT12"}]
        if (!key.startsWith("floppy-") && value("disk-basic") !== "on") {
            formats.push({value: 16, label: "FAT16"})
            if (logicalDrives)
                formats.push({value: 32, label: "FAT32"})
        }
        return formats
    }

    function diskFormatHint(key) {
        if (value("disk-basic") === "on")
            return qsTr("Original Disk BASIC uses FAT12 volumes up to 16 MiB.")
        if (key.startsWith("ide-")) {
            if (value("disk") === "sunrise")
                return qsTr("Sunrise BIOS 2.50 boots from a FAT12 partition.")
            return qsTr("Nextor uses FAT12 and FAT16. FAT32 is available with built-in disk support.")
        }
        return ""
    }

    function choosePartition(path) {
        const result = backend.desktop("machine-draft-inspect-image", path, "", "")
        if (result.Error) {
            driveEditor.problem = qsTr("Could not read the disk image. %1").arg(result.Error)
            return
        }
        driveEditor.problem = ""
        const partitions = result.Partitions || []
        if (partitions.length === 1 && !partitions[0].Error) {
            drivePath.text = path
            driveEditor.partition = partitions[0].Number
            return
        }
        partitionPicker.imagePath = path
        partitionPicker.partitions = partitions
        const selected = partitions.findIndex(part => !part.Error && part.Number === driveEditor.partition)
        partitionPicker.selectedIndex = selected >= 0 ? selected : partitions.findIndex(part => !part.Error)
        partitionPicker.open()
    }

    Shortcut { sequence: "Escape"; enabled: !settingsError.visible && !compatibilityDialog.visible && !driveEditor.visible; onActivated: editor.close() }
    Shortcut { sequences: [StandardKey.Save]; enabled: !settingsError.visible && !compatibilityDialog.visible && !driveEditor.visible; onActivated: editor.accept() }
    onClosing: close => {
        if (imageCreator.busy || imageEditor.writing) {
            close.accepted = false
            return
        }
        if (imageEditor.reading)
            imageEditor.close()
        const result = cancelMachine()
        if (reportSettingsError(result.Error)) {
            close.accepted = false
        } else if (result.Folder) {
            close.accepted = false
            discardMachineFolder.path = result.Folder
            discardMachineFolder.open()
        } else {
            inputPorts.stopTest()
        }
    }

    ConfirmationDialog {
        id: discardMachineFolder
        property string path: ""
        anchors.centerIn: Overlay.overlay
        width: Math.min(editor.width - 40, 510)
        title: qsTr("Discard new machine?")
        Label {
            Layout.fillWidth: true
            text: qsTr("Move the new machine folder and its contents to the Trash?\n%1").arg(discardMachineFolder.path)
            textFormat: Text.PlainText
            wrapMode: Text.Wrap
            Layout.minimumWidth: 0
        }
        footer: ActionButtonBox {
            onRejected: discardMachineFolder.reject()
            ActionButton {
                text: qsTr("Cancel")
                DialogButtonBox.buttonRole: DialogButtonBox.RejectRole
            }
            ActionButton {
                text: qsTr("Keep folder")
                onClicked: discardMachineFolder.finish("keep")
            }
            ActionButton {
                text: qsTr("Move to Trash")
                onClicked: discardMachineFolder.finish("trash")
            }
        }
        function finish(action) {
            const result = editor.cancelMachine(action)
            if (editor.reportSettingsError(result.Error))
                return
            close()
            editor.close()
        }
    }

    Component {
        id: filePicker
        FileDialog {}
    }
    Component {
        id: folderPicker
        FolderDialog {}
    }
    DiskImageCreator {
        id: imageCreator
        transientParent: editor
        property string diskKey: ""
        floppyAllowed: !diskKey.startsWith("ide-")
        hardAllowed: editor.logicalDrives || diskKey.startsWith("ide-")
        preferFAT12: diskKey.startsWith("ide-") && editor.value("disk") === "sunrise"
        formats: editor.diskFormats(diskKey)
        formatHint: editor.diskFormatHint(diskKey)
        localPath: editor.localPath
        fileUrl: path => editor.backend.folderUrl(path)
        createImage: (path, plan, done) => {
            editor.diskImageAction("machine-draft-create-image", diskKey, path, plan, result => {
                if (result.Created && !result.Error) {
                    drivePath.text = result.Created.Path
                    driveWritable.checked = true
                    driveEditor.partition = result.Created.Partition
                    driveEditor.problem = result.Created.Attachable ? ""
                        : qsTr("Format a partition before assigning this image.")
                    driveEditor.open()
                }
                done(result)
            })
        }
    }

    DiskPartitionEditor {
        id: imageEditor
        transientParent: editor
        property string diskKey: ""
        formats: editor.diskFormats(diskKey)
        formatHint: editor.diskFormatHint(diskKey)
        localPath: editor.localPath
        inspectImage: (path, done) => editor.diskImageAction("machine-draft-image-layout", diskKey, path, {}, done)
        editImage: (path, plan, done) => editor.diskImageAction("machine-draft-edit-image", diskKey, path, plan, done)
        cancelRead: editor.cancelDiskRead
    }

    Menu {
        id: driveModes
        objectName: "machineDriveModes"
        property string diskKey: ""
        property bool adding: false
        readonly property string currentKind: adding ? "" : editor.driveKind(diskKey)
        readonly property var kinds: {
            const images = ["open-image", "new-image"]
            const choices = editor.logicalDrives ? ["folder", ...images, "cwd", "empty"] : [...images, "empty"]
            const current = currentKind === "image" ? "open-image" : currentKind
            return current ? [current, ...choices.filter(kind => kind !== current)] : choices
        }

        onAboutToShow: {
            for (let i = 0; i < count; ++i)
                itemAt(i).checked = itemAt(i).checkable
        }

        Instantiator {
            model: driveModes.kinds
            onObjectAdded: (index, item) => driveModes.insertItem(index, item)
            onObjectRemoved: (index, item) => driveModes.removeItem(item)
            delegate: MenuItem {
                required property string modelData
                text: modelData === "open-image" ? qsTr("Open existing image…")
                      : modelData === "new-image" ? qsTr("Create new image…")
                      : editor.driveKindLabel(modelData)
                checkable: modelData === driveModes.currentKind
                checked: checkable
                onTriggered: {
                    const action = modelData === "open-image" ? "open" : modelData === "new-image" ? "create" : ""
                    editor.openDriveEditor(driveModes.diskKey, action ? "image" : modelData, driveModes.adding, action)
                }
            }
        }
    }

    ActionDialog {
        id: driveEditor
        objectName: "machineDriveEditor"
        property string diskKey: ""
        property string kind: ""
        property bool adding: false
        property double partition: 0
        property string problem: ""
        readonly property bool hasPath: kind === "folder" || kind === "image"
        readonly property bool logicalImage: editor.logicalDrives && kind === "image"
        readonly property bool canEditPartitions: logicalImage || diskKey.startsWith("ide-")
        anchors.centerIn: Overlay.overlay
        width: Math.min(editor.width - 32, hasPath ? 570 : 380)
        padding: 16
        topPadding: 0
        bottomPadding: 0
        spacing: 12
        modal: true
        closePolicy: Popup.CloseOnEscape
        title: adding ? qsTr("Add drive %1").arg(diskKey.slice(-1).toUpperCase() + ":")
                      : qsTr("Edit drive %1").arg(editor.driveRows.find(row => row.key === diskKey)?.label || "")
        onOpened: (hasPath ? drivePath : applyDrive).forceActiveFocus()

        background: Rectangle {
            radius: 8
            color: colors.base
            border.color: ControlColors.outline(color, colors.text)
        }

        header: Label {
            text: driveEditor.title
            textFormat: Text.PlainText
            wrapMode: Text.Wrap
            leftPadding: driveEditor.leftPadding
            rightPadding: driveEditor.rightPadding
            topPadding: driveEditor.padding
            font.pixelSize: 18
            font.weight: Font.DemiBold
        }

        function browseMedium() {
            const folder = kind === "folder"
            editor.pickPath(drivePath.text, folder ? "folder" : "file",
                            folder ? qsTr("Choose a disk folder") : qsTr("Choose a disk image"), path => {
                if (logicalImage)
                    editor.choosePartition(path)
                else
                    drivePath.text = path
            })
        }

        function submit() {
            const payload = {
                Kind: kind, Path: hasPath ? drivePath.text.trim() : "",
                Writable: kind === "image" && driveWritable.checked,
                Partition: logicalImage ? partition : 0,
                Controller: logicalImage ? driveController.currentValue : "",
                Bus: logicalImage && driveController.currentValue === "virt" ? driveBus.currentValue : "",
                Port: logicalImage && driveController.currentValue ? drivePort.currentValue : ""
            }
            const result = editor.saveDrive(diskKey, JSON.stringify(payload), "edit")
            problem = result.Error || ""
            if (problem)
                return
            editor.driveKey = diskKey
            close()
            if (result.Compatibility)
                editor.showCompatibility(result.Compatibility)
        }

        contentItem: ColumnLayout {
            spacing: 10
            Label {
                Layout.fillWidth: true
                text: editor.driveKindLabel(driveEditor.kind)
                wrapMode: Text.Wrap
            }
            RowLayout {
                Layout.fillWidth: true
                visible: driveEditor.hasPath
                spacing: 8
                TextField {
                    id: drivePath
                    objectName: "machineDiskPath"
                    Layout.fillWidth: true
                    Layout.minimumWidth: 0
                    placeholderText: qsTr("Path")
                    Accessible.name: placeholderText
                    selectByMouse: true
                    onAccepted: {
                        if (applyDrive.enabled)
                            driveEditor.submit()
                    }
                }
                ActionButton {
                    text: qsTr("Browse…")
                    onClicked: driveEditor.browseMedium()
                }
            }
            Flow {
                Layout.fillWidth: true
                spacing: 6
                visible: driveEditor.kind === "image"
                ActionButton {
                    visible: driveEditor.logicalImage
                    enabled: !!drivePath.text.trim()
                    text: qsTr("Choose partition…")
                    onClicked: editor.choosePartition(drivePath.text.trim())
                }
                ActionButton {
                    visible: driveEditor.canEditPartitions
                    enabled: !!drivePath.text.trim()
                    text: qsTr("Edit partitions…")
                    onClicked: {
                        imageEditor.diskKey = driveEditor.diskKey
                        const result = editor.backend.desktop("machine-draft-browse", drivePath.text, "", "")
                        imageEditor.initialFolder = editor.backend.folderUrl(result.Folder || "")
                        imageEditor.open(drivePath.text.trim())
                    }
                }
            }
            Label {
                visible: driveEditor.logicalImage && !!drivePath.text.trim()
                text: driveEditor.partition ? qsTr("Partition %1").arg(driveEditor.partition)
                                            : qsTranslate("DiskPartitionControls", "Whole disk")
            }
            CheckBox {
                id: driveWritable
                visible: driveEditor.kind === "image"
                text: qsTranslate("MachineFields", "Writable image")
            }
            GridLayout {
                Layout.fillWidth: true
                visible: driveEditor.logicalImage
                columns: 2
                Label { text: qsTranslate("MachineFields", "Guest controller") }
                ComboBox {
                    id: driveController
                    Layout.fillWidth: true
                    textRole: "label"
                    valueRole: "value"
                    model: [
                        {value: "", label: qsTranslate("MachineFields", "None")},
                        {value: "virt", label: qsTranslate("MachineFields", "Virtual")},
                        {value: "sunrise", label: "Sunrise"}
                    ]
                }
                Label {
                    visible: driveBus.visible
                    text: qsTranslate("MachineFields", "Image interface")
                }
                ComboBox {
                    id: driveBus
                    visible: driveController.currentValue === "virt"
                    Layout.fillWidth: true
                    textRole: "label"
                    valueRole: "value"
                    model: [{value: "ide", label: "IDE"}, {value: "floppy", label: qsTranslate("MachineFields", "Floppy")}]
                }
                Label {
                    visible: drivePort.visible
                    text: qsTranslate("MachineFields", "Controller port")
                }
                ComboBox {
                    id: drivePort
                    visible: !!driveController.currentValue
                    Layout.fillWidth: true
                    textRole: "label"
                    valueRole: "value"
                    model: [{value: "", label: qsTranslate("MachineFields", "Automatic")}, {value: "0", label: "0"}, {value: "1", label: "1"}]
                }
            }
            Label {
                Layout.fillWidth: true
                visible: !!text
                text: driveEditor.problem
                textFormat: Text.PlainText
                wrapMode: Text.Wrap
            }
        }
        footer: Pane {
            padding: driveEditor.padding
            topPadding: 0
            background: null

            contentItem: RowLayout {
                spacing: 8
                Item { Layout.fillWidth: true }
                ActionButton {
                    text: qsTr("Cancel")
                    onClicked: driveEditor.reject()
                }
                ActionButton {
                    id: applyDrive
                    text: driveEditor.adding ? qsTr("Add") : qsTr("Apply")
                    highlighted: true
                    enabled: !driveEditor.hasPath || !!drivePath.text.trim()
                    onClicked: driveEditor.submit()
                }
            }
        }
    }

    component DiskTableLine: RowLayout {
        id: line
        required property string drive
        required property string medium
        required property string connection
        required property string access
        property bool heading: false

        spacing: 10
        Label {
            Layout.preferredWidth: 74
            text: line.drive
            elide: Text.ElideRight
            font.weight: Font.DemiBold
        }
        Label {
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            text: line.medium
            elide: Text.ElideMiddle
            font.weight: line.heading ? Font.DemiBold : Font.Normal
            textFormat: Text.PlainText
        }
        Label {
            Layout.preferredWidth: Math.max(100, line.width * 0.27)
            text: line.connection
            elide: Text.ElideRight
            font.weight: line.heading ? Font.DemiBold : Font.Normal
        }
        Label {
            Layout.preferredWidth: Math.max(112, line.width * 0.23)
            text: line.access
            elide: Text.ElideRight
            font.weight: line.heading ? Font.DemiBold : Font.Normal
        }
    }

    SettingsWindow {
        id: settingsError
        objectName: "machineSettingsError"
        transientParent: editor
        width: 460
        minimumHeight: 150
        height: Math.max(minimumHeight, preferredHeight)
        title: qsTr("Check machine settings")
        dismissText: qsTranslate("QPlatformTheme", "OK")

        body: ColumnLayout {
            spacing: 12
            Label {
                Layout.fillWidth: true
                text: editor.error
                textFormat: Text.PlainText
                wrapMode: Text.Wrap
            }
            Label {
                Layout.fillWidth: true
                text: qsTr("Correct the settings and try again.")
                wrapMode: Text.Wrap
            }
        }
    }

    SettingsWindow {
        id: compatibilityDialog
        objectName: "settingsCompatibility"
        transientParent: editor
        width: 570
        minimumHeight: 220
        height: Math.max(minimumHeight, preferredHeight)
        title: qsTr("Confirm settings changes")
        confirmChanges: true
        canConfirm: !downloading && !!option && !option.ROM
        confirmObjectName: "confirmSettingsCompatibility"
        dismissObjectName: "cancelSettingsCompatibility"
        property var options: []
        property int selected: 0
        property string problem: ""
        readonly property bool downloading: collection.busy
        property bool retrySave: false
        readonly property var option: options[selected]

        onActiveChanged: {
            if (active && !activeFocusItem)
                dismissButton.forceActiveFocus()
        }
        onClosing: {
            collection.cancel()
            if (options.length) {
                editor.resolveCompatibility("cancel", selected)
                options = []
            }
        }
        onConfirmed: {
            const result = editor.resolveCompatibility("accept", selected)
            problem = result.Error || ""
            if (result.Compatibility)
                options = result.Compatibility
            else if (!result.Error) {
                options = []
                close()
                if (retrySave)
                    Qt.callLater(editor.accept)
            }
        }

        body: ColumnLayout {
            spacing: 12

            ComboBox {
                objectName: "settingsCompatibilityOption"
                Layout.fillWidth: true
                visible: compatibilityDialog.options.length > 1
                enabled: !compatibilityDialog.downloading
                Accessible.name: qsTr("Compatible configuration")
                model: compatibilityDialog.options.map(option => option.Label === "dos1"
                    ? qsTr("Use DOS1") : qsTr("Keep IDE images with Sunrise"))
                currentIndex: compatibilityDialog.selected
                onActivated: {
                    compatibilityDialog.selected = currentIndex
                    compatibilityDialog.problem = ""
                }
            }

            RowLayout {
                visible: compatibilityDialog.option?.Changes?.length > 0
                Layout.fillWidth: true
                Layout.rightMargin: 12
                spacing: 12
                Label { Layout.fillWidth: true; Layout.preferredWidth: 3; text: qsTr("Setting"); font.bold: true }
                Label { Layout.fillWidth: true; Layout.preferredWidth: 2; text: qsTr("Current"); font.bold: true }
                Label { Layout.fillWidth: true; Layout.preferredWidth: 2; text: qsTr("Proposed"); font.bold: true }
            }

            ListView {
                Layout.fillWidth: true
                Layout.preferredHeight: Math.min(contentHeight, editor.height * 0.39)
                visible: count > 0
                clip: true
                spacing: 3
                model: compatibilityDialog.option?.Changes || []
                ScrollBar.vertical: ScrollBar {}
                delegate: RowLayout {
                    id: changeRow
                    required property var modelData
                    width: ListView.view.width - 12
                    spacing: 12
                    Label {
                        Layout.fillWidth: true
                        Layout.preferredWidth: 3
                        text: editor.compatibilityLabel(changeRow.modelData)
                        textFormat: Text.PlainText
                        wrapMode: Text.Wrap
                    }
                    Label {
                        Layout.fillWidth: true
                        Layout.preferredWidth: 2
                        text: changeRow.modelData.Before ? qsTranslate("MachineFields", changeRow.modelData.Before) : "—"
                        textFormat: Text.PlainText
                        wrapMode: Text.WrapAnywhere
                    }
                    Label {
                        Layout.fillWidth: true
                        Layout.preferredWidth: 2
                        text: changeRow.modelData.After ? qsTranslate("MachineFields", changeRow.modelData.After)
                            : /^(drive-[a-h]|floppy-[12]|ide-[12]|cartridge)$/.test(changeRow.modelData.Key) ? qsTr("Disconnected") : "—"
                        textFormat: Text.PlainText
                        wrapMode: Text.WrapAnywhere
                    }
                }
            }

            Label {
                Layout.fillWidth: true
                visible: !!compatibilityDialog.option?.ROM
                text: qsTr("This configuration needs %1.").arg(compatibilityDialog.option?.ROM?.Path || "")
                textFormat: Text.PlainText
                wrapMode: Text.WrapAnywhere
            }
            ROMDownload {
                id: collection
                Layout.fillWidth: true
                visible: !!compatibilityDialog.option?.ROM?.Collection
                backend: editor.backend
                choice: String(compatibilityDialog.selected)
                onFinished: result => {
                    compatibilityDialog.problem = result.Error || ""
                    if (result.Compatibility)
                        compatibilityDialog.options = result.Compatibility
                }
            }
            ActionButton {
                visible: !!compatibilityDialog.option?.ROM?.DownloadURL
                text: qsTranslate("MachineField", "Download firmware…")
                onClicked: Qt.openUrlExternally(compatibilityDialog.option.ROM.DownloadURL)
            }
            ActionButton {
                visible: !!compatibilityDialog.option?.ROM
                enabled: !compatibilityDialog.downloading
                text: compatibilityDialog.option?.ROM?.Picker === "file" ? qsTr("Choose ROM file…") : qsTr("Choose shared ROM folder…")
                onClicked: {
                    const rom = compatibilityDialog.option.ROM
                    const choice = compatibilityDialog.selected
                    const start = rom.Picker === "file" ? rom.Path : editor.backend.desktop("settings", "", "", "").ROMDirectory
                    editor.pickPath(start, rom.Picker, text, path => {
                        const result = editor.resolveCompatibility("rom", choice, path)
                        compatibilityDialog.problem = result.Error || ""
                        if (result.Compatibility)
                            compatibilityDialog.options = result.Compatibility
                    }, rom.Picker === "file" ? [qsTr("ROM files (*.rom *.ROM *.bin *.BIN)"), qsTr("All files (*)")] : [],
                    compatibilityDialog)
                }
            }
            Label {
                Layout.fillWidth: true
                visible: text.length > 0
                text: compatibilityDialog.problem || (editor.activeProfile ? qsTr("Changes take effect the next time this machine starts.") : "")
                textFormat: Text.PlainText
                wrapMode: Text.Wrap
            }
        }
    }

    DiskVolumePicker {
        id: partitionPicker
        objectName: "machinePartitionPicker"
        width: Math.min(editor.width - 40, 440)
        onPartitionChosen: number => {
            drivePath.text = imagePath
            driveEditor.partition = number
        }
    }

    PresetSettingsWindow {
        id: presets
        transientParent: editor
        backend: editor.backend
        showSoundFonts: editor.value("midi-engine") !== "munt"
    }

    component FieldEditor: MachineField {
        backend: editor.backend
        error: editor.error
        pendingValue: editor.pendingText[spec.Key] ?? spec.Value
        maxMenuHeight: Math.min(420, editor.height - 50)
        onChanged: (key, value) => editor.changeField(key, value)
        onEdited: (key, value) => editor.pendingText[key] = value
        onCommitted: editor.flushText()
        onBrowse: (key, picker) => editor.browse(key, picker)
    }

    component FieldRows: Repeater {
        id: fields
        property var fieldSpecs: editor.sectionFields
        property bool editable: true
        model: visible ? fieldSpecs : []
        delegate: FieldEditor {
            required property var modelData
            spec: modelData
            enabled: fields.editable && (spec.Key !== "v9990-square-pixels" || editor.value("gfx9000") === "on")
        }
    }

    component SoundDevice: SettingsFrame {
        id: device
        required property var spec
        readonly property var settings: editor.fields.filter(field => field.Group === "sound-" + spec.Key)
        readonly property bool collapsed: !!editor.collapsedSoundDevices[spec.Key]
        readonly property string summary: {
            switch (spec.Key) {
            case "darky": return editor.value("darky-model") === "jr" ? "AY-3-8910" : "AY8930"
            case "msx-audio": return [editor.label("msx-audio-model"), editor.label("msx-audio-ram")].filter(Boolean).join(" · ")
            case "moonsound": return editor.label("moonsound-ram")
            default: return ""
            }
        }
        objectName: "machineSoundDevice-" + spec.Key

        RowLayout {
            Layout.fillWidth: true
            FieldEditor {
                spec: device.spec
                labeledCheckBox: true
            }
            Label {
                visible: device.collapsed && device.settings.length > 0 && !!device.summary
                text: device.summary
                elide: Text.ElideRight
                Layout.maximumWidth: 140
            }
            ToolButton {
                objectName: "machineSoundDetails-" + device.spec.Key
                visible: device.settings.length > 0
                text: device.collapsed ? "▸" : "▾"
                Accessible.name: device.collapsed ? qsTr("Show %1 settings").arg(qsTranslate("MachineFields", device.spec.Label))
                                                 : qsTr("Hide %1 settings").arg(qsTranslate("MachineFields", device.spec.Label))
                onClicked: editor.setSoundDeviceCollapsed(device.spec.Key, !device.collapsed)
            }
        }
        ColumnLayout {
            Layout.fillWidth: true
            Layout.leftMargin: 12
            visible: device.settings.length > 0 && !device.collapsed
            FieldRows { model: device.settings }
        }
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        GridLayout {
            Layout.fillWidth: true
            Layout.fillHeight: true
            columns: 3
            rowSpacing: 0
            columnSpacing: 0

            ListView {
                id: categories
                objectName: "machineCategories"
                Layout.rowSpan: 2
                Layout.preferredWidth: 178
                Layout.fillHeight: true
                clip: true
                model: editor.groups
                currentIndex: editor.groups.findIndex(group => group.key === editor.section)
                boundsBehavior: Flickable.StopAtBounds

                delegate: ItemDelegate {
                    id: category
                    required property var modelData
                    objectName: "machineCategory-" + modelData.key
                    width: ListView.view.width
                    highlighted: modelData.key === editor.section
                    Accessible.name: modelData.title
                    onClicked: editor.selectSection(modelData.key)
                    background: Rectangle {
                        color: category.highlighted ? Qt.alpha(colors.highlight, 0.22)
                             : category.hovered ? Qt.alpha(colors.windowText, 0.08) : "transparent"
                    }
                    contentItem: RowLayout {
                        MachineArt {
                            subject: category.modelData.icon
                            Layout.preferredWidth: 24
                            Layout.preferredHeight: 24
                        }
                        Label {
                            Layout.fillWidth: true
                            Layout.minimumWidth: 0
                            text: category.modelData.title
                            wrapMode: Text.Wrap
                        }
                    }
                }
                ScrollBar.vertical: ScrollBar {}
            }

            Rectangle {
                Layout.rowSpan: 2
                Layout.preferredWidth: 1
                Layout.fillHeight: true
                color: ControlColors.divider(colors.window, colors.windowText)
            }

            ColumnLayout {
                Layout.row: 0
                Layout.column: 2
                Layout.fillWidth: true
                Layout.leftMargin: 18
                Layout.rightMargin: 18
                Layout.topMargin: 16
                visible: editor.section === "system"
                spacing: 8

                Label {
                    Layout.fillWidth: true
                    text: editor.groups.find(group => group.key === "system")?.title || ""
                    font.pixelSize: 19
                    font.weight: Font.DemiBold
                }
                TabBar {
                    objectName: "machineSystemTabs"
                    Layout.fillWidth: true
                    currentIndex: editor.machineTab
                    onCurrentIndexChanged: {
                        if (!editor.visible || editor.section !== "system" || currentIndex === editor.machineTab)
                            return
                        if (!editor.flushText()) {
                            setCurrentIndex(editor.machineTab)
                            return
                        }
                        editor.machineTab = currentIndex
                        form.contentItem.contentY = 0
                    }
                    TabButton {
                        objectName: "machineGeneralTab"
                        text: qsTr("General")
                    }
                    TabButton {
                        objectName: "machineRegionTab"
                        text: qsTr("Language and region")
                    }
                }
            }

            ColumnLayout {
                Layout.row: 0
                Layout.column: 2
                Layout.fillWidth: true
                Layout.leftMargin: 18
                Layout.rightMargin: 18
                Layout.topMargin: 16
                visible: editor.section === "network"
                spacing: 8

                Label {
                    Layout.fillWidth: true
                    text: editor.groups.find(group => group.key === "network")?.title || ""
                    font.pixelSize: 19
                    font.weight: Font.DemiBold
                }
                TabBar {
                    objectName: "machineNetworkTabs"
                    Layout.fillWidth: true
                    currentIndex: editor.networkTab
                    onCurrentIndexChanged: {
                        if (editor.section !== "network" || currentIndex === editor.networkTab)
                            return
                        if (!editor.flushText()) {
                            setCurrentIndex(editor.networkTab)
                            return
                        }
                        editor.networkTab = currentIndex
                        form.contentItem.contentY = 0
                    }
                    TabButton {
                        objectName: "machineNetworkGeneralTab"
                        text: qsTr("General")
                    }
                    TabButton {
                        objectName: "machineNetworkAdvancedTab"
                        text: qsTr("Advanced")
                    }
                }
            }

            ColumnLayout {
                Layout.row: 0
                Layout.column: 2
                Layout.fillWidth: true
                Layout.leftMargin: 18
                Layout.rightMargin: 18
                Layout.topMargin: 16
                visible: editor.section === "sound"
                spacing: 8

                Label {
                    Layout.fillWidth: true
                    text: editor.groups.find(group => group.key === "sound")?.title || ""
                    font.pixelSize: 19
                    font.weight: Font.DemiBold
                }

                CheckBox {
                    objectName: "machineField-mute"
                    text: qsTranslate("MachineFields", "Enable sound")
                    checked: editor.soundEnabled
                    onToggled: {
                        const requested = checked ? "off" : "on"
                        checked = Qt.binding(() => editor.soundEnabled)
                        editor.changeField("mute", requested)
                    }
                }

                TabBar {
                    id: soundTabs
                    objectName: "machineSoundTabs"
                    Layout.fillWidth: true
                    currentIndex: editor.soundTab
                    onCurrentIndexChanged: {
                        if (editor.section !== "sound" || currentIndex === editor.soundTab)
                            return
                        if (!editor.flushText()) {
                            setCurrentIndex(editor.soundTab)
                            return
                        }
                        editor.soundTab = currentIndex
                        form.contentItem.contentY = 0
                    }
                    TabButton {
                        objectName: "machineSoundDevicesTab"
                        text: qsTr("Devices")
                    }
                    TabButton {
                        objectName: "machineSoundSynthesizerTab"
                        text: qsTr("Synthesizer")
                    }
                    TabButton {
                        objectName: "machineSoundAdvancedTab"
                        text: qsTr("Advanced")
                    }
                }
            }

            ScrollView {
                id: form
                Layout.row: 1
                Layout.column: 2
                Layout.fillWidth: true
                Layout.fillHeight: true
                contentWidth: availableWidth
                clip: true

                ColumnLayout {
                    width: form.availableWidth - 36
                    x: 18
                    y: 16
                    spacing: 12

                    Label {
                        Layout.fillWidth: true
                        visible: editor.section !== "sound" && editor.section !== "system" && editor.section !== "network"
                        text: editor.groups.find(group => group.key === editor.section)?.title || ""
                        font.pixelSize: 19
                        font.weight: Font.DemiBold
                    }

                    SettingsFrame {
                        visible: editor.section === "system" && editor.machineTab === 0
                        RowLayout {
                            Layout.fillWidth: true
                            spacing: 10
                            Label {
                                Layout.preferredWidth: 155
                                text: qsTr("Machine name")
                            }
                            TextField {
                                id: nameInput
                                objectName: "machineDraftName"
                                Layout.fillWidth: true
                                Accessible.name: qsTr("Machine name")
                                selectByMouse: true
                                onTextEdited: editor.machineNameEdited = true
                                onAccepted: editor.accept()
                            }
                        }
                        FieldRows {}
                    }

                    SettingsFrame {
                        visible: editor.section === "graphics"
                        FieldRows {}
                    }

                    SettingsFrame {
                        visible: editor.section === "media"
                        FieldRows { fieldSpecs: editor.sectionFields.filter(field => !editor.isCassetteField(field.Key)) }
                    }

                    SettingsFrame {
                        visible: editor.section === "media"
                        FieldRows { fieldSpecs: editor.sectionFields.filter(field => editor.isCassetteField(field.Key)) }
                    }

                    SettingsFrame {
                        visible: editor.networkAdvanced
                        FieldRows { fieldSpecs: editor.sectionFields.filter(field => field.Key === "scheduler-window-ms") }
                        Label {
                            Layout.fillWidth: true
                            wrapMode: Text.Wrap
                            text: qsTr("A scheduler window of 0 follows video field and serial deadlines. Clear the value to restore the default.")
                        }
                    }

                    SettingsFrame {
                        visible: editor.networkAdvanced
                        FieldRows {
                            fieldSpecs: editor.sectionFields.filter(field => field.Key.startsWith("serial-rx-"))
                            editable: editor.serialReceiveEnabled
                        }
                        Label {
                            Layout.fillWidth: true
                            wrapMode: Text.Wrap
                            text: editor.serialReceiveEnabled
                                ? qsTr("Clear either field for automatic settings. Grace: 0–10000 ms. Queue: 1–3145728 bytes. Zero grace uses only the hardware buffer.")
                                : qsTr("Enable RS-232 or the classroom network to configure the receive queue.")
                        }
                    }

                    RegionSettings {
                        visible: editor.section === "system" && editor.machineTab === 1
                        backend: editor.backend
                        error: editor.error
                        fields: editor.fields.filter(field => field.Group === "region")
                        pendingText: editor.pendingText
                        dialogParent: Overlay.overlay
                        maxMenuHeight: Math.min(420, editor.height - 50)
                        diagramAction: "machine-draft-keyboard"
                        onChanged: (key, value) => editor.changeField(key, value)
                        onEdited: (key, value) => editor.pendingText[key] = value
                        onCommitted: editor.flushText()
                        beforeDiagram: () => editor.flushText()
                        onFailed: message => editor.reportSettingsError(message)
                    }

                    SettingsFrame {
                        visible: editor.section === "network" && !editor.networkAdvanced
                        FieldRows { fieldSpecs: editor.sectionFields.filter(field => !editor.isEthernetField(field.Key)) }
                    }

                    SettingsFrame {
                        visible: editor.section === "network" && !editor.networkAdvanced
                        FieldRows { fieldSpecs: editor.sectionFields.filter(field => editor.isEthernetField(field.Key)) }
                        ActionButton {
                            objectName: "networkNatSettings"
                            visible: editor.natSelected
                            text: editor.natSettingsExpanded ? qsTr("Hide NAT settings") : qsTr("Show NAT settings")
                            onClicked: {
                                if (editor.flushText())
                                    editor.natSettingsExpanded = !editor.natSettingsExpanded
                            }
                        }
                        FieldRows {
                            model: editor.natSelected && editor.natSettingsExpanded
                                ? editor.fields.filter(field => field.Key.startsWith("ethernet-user-")) : []
                        }
                    }

                    PortForwardSettings {
                        Layout.fillWidth: true
                        visible: editor.natSelected && editor.natSettingsExpanded && editor.value("ethernet-user-ipv4") === "on"
                        forwards: editor.ethernetForwards
                        saveForwards: forwards => {
                            if (!editor.flushText())
                                return editor.error
                            const result = editor.saveField("ethernet-user-forwards", JSON.stringify(forwards))
                            if (result.Compatibility)
                                editor.showCompatibility(result.Compatibility)
                            return result.Error || ""
                        }
                    }

                    SettingsFrame {
                        visible: editor.section === "storage"
                        FieldRows {}
                        Label {
                            Layout.fillWidth: true
                            visible: editor.logicalDrives && editor.value("disk-basic") === "on"
                            wrapMode: Text.Wrap
                            text: qsTr("Default compatibility applies to the built-in shell opened from Disk BASIC.")
                        }
                    }

                    ColumnLayout {
                        objectName: "machineSoundOptions"
                        Layout.fillWidth: true
                        visible: editor.section === "sound"
                        enabled: editor.soundEnabled

                        ColumnLayout {
                            Layout.fillWidth: true
                            visible: editor.soundTab === 0
                            spacing: 6
                            Repeater {
                                model: editor.fields.filter(field => field.Group === "sound")
                                delegate: SoundDevice {
                                    required property var modelData
                                    spec: modelData
                                }
                            }
                        }

                        ColumnLayout {
                            Layout.fillWidth: true
                            visible: editor.synthesizerSelected
                            spacing: 12
                            Repeater {
                                model: editor.synthesizerFields
                                delegate: FieldEditor {
                                    required property var modelData
                                    spec: modelData
                                }
                            }

                            Label {
                                Layout.fillWidth: true
                                visible: !editor.fieldsByKey["midi-engine"]
                                text: qsTr("MIDI synthesis requires an MSX turbo R or a Yamaha SFG module.")
                                wrapMode: Text.Wrap
                            }

                            SoundFontSettings {
                                id: soundFontSettings
                                Layout.fillWidth: true
                                visible: !!editor.fieldsByKey["midi-engine"]
                                         && editor.value("midi-engine") !== "munt"
                                fonts: editor.soundFonts
                                maximum: editor.maxSoundFonts
                                maximumOffset: editor.maxBankOffset
                                saveFonts: fonts => editor.changeField("soundfonts", JSON.stringify(fonts))
                                onBrowseRequested: path => editor.pickPath(path, "file", qsTr("Add SoundFont"),
                                    soundFontSettings.addFont, [qsTr("SoundFont files (*.sf2 *.sf3 *.SF2 *.SF3)"), qsTr("All files (*)")])
                            }

                            ActionButton {
                                objectName: "browseMachinePresets"
                                visible: !!editor.fieldsByKey["midi-engine"]
                                enabled: editor.value("midi-engine") === "munt" || editor.soundFonts.length > 0
                                text: qsTr("Browse presets…")
                                onClicked: {
                                    if (editor.flushText())
                                        presets.open()
                                }
                            }

                            SettingsGroup {
                                title: editor.value("midi-engine") === "munt"
                                       ? qsTr("MSX-MIDI / Munt") : qsTr("MSX-MIDI / FluidSynth")
                                Layout.fillWidth: true
                                visible: !!editor.fieldsByKey["midi-gain-db"]
                                MidiMixControls {
                                    anchors.fill: parent
                                    gainDB: Number(editor.value("midi-gain-db")) || 0
                                    muted: editor.value("midi-muted") === "on"
                                    showEffects: editor.value("midi-engine") !== "munt"
                                    reverb: editor.value("midi-reverb") !== "off"
                                    chorus: editor.value("midi-chorus") !== "off"
                                    onGainEdited: gain => editor.changeField("midi-gain-db", String(gain))
                                    onMuteEdited: muted => editor.changeField("midi-muted", muted ? "on" : "off")
                                    onReverbEdited: enabled => editor.changeField("midi-reverb", enabled ? "on" : "off")
                                    onChorusEdited: enabled => editor.changeField("midi-chorus", enabled ? "on" : "off")
                                }
                            }

                            ReverbControls {
                                Layout.fillWidth: true
                                visible: !!editor.fieldsByKey["reverb-room-size"]
                                parameters: ({
                                    "reverb-room-size": editor.value("reverb-room-size"),
                                    "reverb-damp": editor.value("reverb-damp"),
                                    "reverb-width": editor.value("reverb-width"),
                                    "reverb-level": editor.value("reverb-level")
                                })
                                onParameterEdited: (key, value) => editor.changeField(key, String(value))
                            }

                            ChorusControls {
                                Layout.fillWidth: true
                                visible: !!editor.fieldsByKey["chorus-depth"]
                                parameters: ({
                                    "chorus-depth": editor.value("chorus-depth"),
                                    "chorus-speed": editor.value("chorus-speed"),
                                    "chorus-level": editor.value("chorus-level"),
                                    "chorus-voices": editor.value("chorus-voices"),
                                    "chorus-waveform": editor.value("chorus-waveform")
                                })
                                onParameterEdited: (key, value) => editor.changeField(key, String(value))
                            }

                            MidiQualityControls {
                                Layout.fillWidth: true
                                visible: !!editor.fieldsByKey["midi-polyphony"]
                                polyphony: Number(editor.value("midi-polyphony"))
                                interpolation: editor.value("midi-interpolation")
                                modes: editor.fieldsByKey["midi-interpolation"]?.Choices ?? []
                                onPolyphonyEdited: value => editor.changeField("midi-polyphony", String(value))
                                onInterpolationEdited: value => editor.changeField("midi-interpolation", value)
                            }
                        }

                        SettingsFrame {
                            visible: editor.soundTab === 2

                            Repeater {
                                model: editor.fields.filter(field => field.Group === "sound-advanced")
                                delegate: ColumnLayout {
                                    id: advanced
                                    required property var modelData
                                    Layout.fillWidth: true
                                    spacing: 4
                                    FieldEditor { spec: advanced.modelData }
                                    Label {
                                        Layout.fillWidth: true
                                        Layout.leftMargin: 165
                                        visible: text.length > 0
                                        wrapMode: Text.Wrap
                                        font.pixelSize: 12
                                        text: {
                                            switch (advanced.modelData.Key) {
                                            case "audio-buffer-ms":
                                                return qsTr("A larger buffer reduces audio dropouts and increases latency.")
                                            case "audio-prefill-ms":
                                                return qsTr("Amount of audio queued before playback starts.")
                                            default:
                                                return ""
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }

                    SettingsFrame {
                        visible: editor.section === "input"
                        InputPortSettings {
                            id: inputPorts
                            Layout.fillWidth: true
                            backend: editor.backend
                            ports: [editor.fieldsByKey["port-1"], editor.fieldsByKey["port-2"]]
                            changePort: (key, value, name) => editor.changeField(key, value, name)
                        }
                    }

                    ColumnLayout {
                        Layout.fillWidth: true
                        visible: editor.section === "storage" && (editor.logicalDrives || editor.driveRows.length > 0)
                        spacing: 8

                        SettingsFrame {
                            padding: 3
                            spacing: 0
                            Rectangle {
                                Layout.fillWidth: true
                                Layout.preferredHeight: 28
                                color: ControlColors.tint(colors.base, colors.text, 0.08)
                                DiskTableLine {
                                    anchors.fill: parent
                                    anchors.leftMargin: 10
                                    anchors.rightMargin: 10
                                    heading: true
                                    drive: qsTr("Drive")
                                    medium: qsTr("Medium")
                                    connection: qsTr("Connection")
                                    access: qsTr("Access")
                                }
                            }
                            Repeater {
                                model: editor.section === "storage" ? editor.driveRows : []
                                delegate: ItemDelegate {
                                    id: driveRow
                                    required property var modelData
                                    objectName: "machineDrive-" + modelData.key
                                    Layout.fillWidth: true
                                    implicitHeight: 29
                                    horizontalPadding: 10
                                    highlighted: editor.selectedDriveKey === modelData.key
                                    hoverEnabled: true
                                    Accessible.name: [cells.drive, cells.medium, cells.connection, cells.access].join(", ")
                                    onClicked: {
                                        if (editor.flushText())
                                            editor.driveKey = modelData.key
                                    }
                                    onDoubleClicked: editor.showDriveModes(driveRow, modelData.key, false)
                                    background: Rectangle {
                                        color: driveRow.highlighted ? ControlColors.tint(colors.base, colors.highlight, 0.25)
                                               : driveRow.hovered ? ControlColors.tint(colors.base, colors.text, 0.06) : colors.base
                                        border.color: driveRow.visualFocus ? colors.highlight : "transparent"
                                        Rectangle {
                                            width: 2
                                            height: parent.height
                                            visible: driveRow.highlighted
                                            color: colors.highlight
                                        }
                                        Rectangle {
                                            width: parent.width
                                            height: 1
                                            visible: !driveRow.highlighted && !driveRow.visualFocus
                                            color: ControlColors.divider(colors.base, colors.text)
                                        }
                                    }
                                    contentItem: DiskTableLine {
                                        id: cells
                                        drive: driveRow.modelData.label
                                        medium: editor.driveMedium(driveRow.modelData.key)
                                        connection: editor.driveConfigured(driveRow.modelData.key) || !editor.logicalDrives
                                            ? editor.connection(driveRow.modelData.key) : "—"
                                        access: editor.access(driveRow.modelData.key)
                                    }
                                }
                            }

                        }

                        RowLayout {
                            Layout.fillWidth: true
                            ActionButton {
                                id: addDisk
                                objectName: "machineAddDisk"
                                visible: editor.logicalDrives
                                enabled: !!editor.nextDriveKey
                                text: qsTr("Add")
                                onClicked: editor.showDriveModes(addDisk, editor.nextDriveKey, true)
                            }
                            ActionButton {
                                id: editDisk
                                objectName: "machineEditDisk"
                                enabled: !!editor.selectedDriveKey
                                text: qsTr("Edit")
                                onClicked: editor.showDriveModes(editDisk, editor.selectedDriveKey, false)
                            }
                            ActionButton {
                                objectName: "machineEjectDisk"
                                enabled: !!editor.selectedDriveKey && editor.driveKind(editor.selectedDriveKey) !== "empty"
                                text: qsTranslate("Main", "Eject")
                                onClicked: editor.changeDrive(editor.selectedDriveKey, "", "eject")
                            }
                            ActionButton {
                                objectName: "machineRemoveDisk"
                                visible: editor.logicalDrives && !!editor.selectedDriveKey
                                text: qsTr("Remove")
                                onClicked: editor.changeDrive(editor.selectedDriveKey, "", "")
                            }
                            Item { Layout.fillWidth: true }
                        }
                    }

                    Item { Layout.preferredHeight: 12 }
                }
            }
        }

        Rectangle {
            Layout.fillWidth: true
            Layout.preferredHeight: 1
            color: ControlColors.divider(colors.window, colors.windowText)
        }

        Label {
            Layout.fillWidth: true
            Layout.leftMargin: 12
            Layout.rightMargin: 12
            Layout.topMargin: visible ? 8 : 0
            visible: text.length > 0
            text: editor.activeProfile ? qsTr("Changes take effect the next time this machine starts.") : ""
            textFormat: Text.PlainText
            wrapMode: Text.Wrap
        }

        RowLayout {
            Layout.fillWidth: true
            Layout.margins: 10
            Item { Layout.fillWidth: true }
            ActionButton {
                objectName: "cancelMachineCreation"
                text: qsTr("Cancel")
                onClicked: editor.close()
            }
            ActionButton {
                objectName: "confirmMachineCreation"
                text: editor.creating ? qsTr("Create") : qsTr("Save")
                enabled: nameInput.text.trim().length > 0
                highlighted: true
                onClicked: editor.accept()
            }
        }
    }
}
