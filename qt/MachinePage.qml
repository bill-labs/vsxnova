import QtCore
import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import "ControlColors.js" as ControlColors

RowLayout {
    id: page
    required property var backend
    required property bool dark
    required property var sessions
    signal launch(string machineId)
    signal showScreen(string machineId)
    signal powerOff(string machineId)

    property var items: []
    property var profile: ({ Fields: [] })
    property var draft: null
    property string selectedID: ""
    property string actionError: ""
    property string storeError: ""
    property var diskJob: null
    readonly property bool writingDisk: !!diskJob && !diskJob.readOnly
    readonly property var machine: items.find(entry => entry.ID === selectedID)
    readonly property string selected: machine?.Name || ""
    readonly property var activeMachine: sessions[selectedID]?.backend
    readonly property bool activeProfile: !!machine && !!activeMachine?.running
    readonly property color muted: dark ? "#b8bdc9" : "#515865"
    readonly property color emphasis: dark ? "#202d47" : "#e6efff"
    readonly property color line: ControlColors.outline(palette.window, palette.windowText)
    readonly property var standards: ({ msx1: "MSX1", msx2: "MSX2", msx2plus: "MSX2+", turbor: "MSX turbo R" })
    readonly property var roles: ({ student: qsTr("Student"), teacher: qsTr("Teacher") })
    readonly property var groups: [
        { key: "system", title: qsTr("Machine"), icon: "cpu" },
        { key: "graphics", title: qsTr("Display"), icon: "display" },
        { key: "sound", title: qsTr("Sound and music"), icon: "sound" },
        { key: "input", title: qsTr("Input"), icon: "input" },
        { key: "network", title: qsTr("Network and ports"), icon: "network" },
        { key: "storage", title: qsTr("Disks"), icon: "drive" },
        { key: "media", title: qsTr("Cartridge and tape"), icon: "floppy" }
    ]
    readonly property var fieldsByKey: {
        const fields = {}
        for (const field of (profile.Fields || []))
            fields[field.Key] = field
        return fields
    }
    readonly property var filtered: {
        const words = search.text.trim().toLocaleLowerCase().split(/\s+/).filter(word => word.length)
        return items.filter(entry => {
            const text = [entry.Name, standards[entry.Standard], roles[entry.Role]].join(" ").toLocaleLowerCase()
            return words.every(word => text.includes(word))
        })
    }
    readonly property string storageArt: value("disks") === "vsx" ? "folder"
                                        : value("disks") === "images" && !value("ide-1") && !value("ide-2") ? "floppy"
                                        : "drive"

    spacing: 0

    Settings {
        id: preferences
        category: "MVP/Machines"
        property string machineID: ""
    }

    Timer {
        interval: 50
        repeat: true
        running: !!page.diskJob
        onTriggered: {
            if (!page.diskJob)
                return
            const result = page.backend.desktop("machine-draft-disk-result", "", "", "")
            if (result.Pending)
                return
            const done = page.diskJob.done
            page.diskJob = null
            if (result.Profile)
                page.draft = result.Profile
            done(result)
        }
    }

    function refresh() {
        const result = backend.desktop("machines", "", "", "")
        storeError = result.Error || result.Problems || ""
        items = result.Machines || []
        if (machine) {
            loadProfile()
            return
        }
        const fallback = items.find(entry => entry.ID === preferences.machineID)
                         || items[0]
        select(fallback ? fallback.ID : "")
    }

    function loadProfile() {
        const result = backend.desktop("profile", selectedID, "", "")
        profile = result.Profile || { Fields: [] }
        if (result.Error)
            actionError = result.Error
    }

    function select(machineId) {
        selectedID = machineId
        preferences.machineID = machineId
        actionError = ""
        if (machineId)
            loadProfile()
        else
            profile = { Fields: [] }
    }

    function openDraft(source, mode = "") {
        const response = backend.desktop("machine-draft", source, mode, "")
        if (response.Error) {
            actionError = response.Error
            return
        }
        draft = response.Profile
        editor.openDraft()
    }

    function finishDraft(name) {
        const response = backend.desktop("machine-draft-save", name, "", "")
        if (response.Error || response.Compatibility)
            return response
        draft = null
        sessions[response.ID]?.backend.setV9990SquarePixels(response.V9990SquarePixels, false)
        search.clear()
        refresh()
        select(response.ID)
        revealSelection()
        return response
    }

    function machineAction(action) {
        const response = backend.desktop(action, selectedID, "", "")
        if (response.Error) {
            actionError = response.Error
            return
        }
        actionError = ""
        if (action === "remove") {
            const next = filtered[machineList.currentIndex + 1] || filtered[machineList.currentIndex - 1]
            preferences.machineID = next ? next.ID : ""
            selectedID = ""
            refresh()
            revealSelection()
        }
    }

    function revealSelection() {
        Qt.callLater(() => {
            if (machineList.currentIndex >= 0)
                machineList.positionViewAtIndex(machineList.currentIndex, ListView.Contain)
        })
    }

    function moveSelection(offset) {
        if (!filtered.length)
            return
        const current = machineList.currentIndex
        const next = current < 0 ? (offset > 0 ? 0 : filtered.length - 1)
                                 : Math.max(0, Math.min(filtered.length - 1, current + offset))
        select(filtered[next].ID)
        revealSelection()
    }

    function startOrShow() {
        if (activeProfile)
            showScreen(selectedID)
        else if (machine && !machine.Problem) {
            actionError = ""
            launch(selectedID)
        }
    }

    function value(key) {
        return fieldsByKey[key]?.Value || ""
    }

    function label(key) {
        const field = fieldsByKey[key]
        const choice = field?.Choices?.find(entry => entry.Value === field.Value)
        return choice ? qsTranslate("MachineFields", choice.Label) : field?.Value || ""
    }

    function fileName(path) {
        const name = path.replace(/\/$/, "").split("/").pop()
        return name || path
    }

    function summary(group) {
        const standard = machine?.Standard
        switch (group) {
        case "system": {
            const ram = value("ram")
            return [
                [standard === "turbor" ? "Z80 / R800" : "Z80", /^\d+$/.test(ram) ? qsTr("%1 KiB").arg(ram) : ram].join(" · "),
                profile.Original ? qsTr("Original ROM") : "C-BIOS"
            ]
        }
        case "graphics": {
            return value("gfx9000") === "on" ? ["V9958 + Graphics9000"] : ["V9958"]
        }
        case "storage": {
            if (value("disks") === "images") {
                const images = ["floppy-1", "floppy-2", "ide-1", "ide-2"].map(key => value(key)).filter(path => path).map(fileName)
                return [label("disk"), ...images]
            }
            if (value("disks") === "vsx") {
                const drives = []
                for (const drive of "abcdefgh") {
                    const key = "drive-" + drive
                    const path = value(key)
                    if (value(key + "-type") === "cwd") {
                        drives.push(drive.toUpperCase() + ": " + qsTranslate("MachineFields", "Current directory"))
                    } else if (path) {
                        const partition = Number(value(key + "-partition"))
                        const source = fileName(path) + (value(key + "-type") === "image" && partition > 0
                            ? qsTr(" · Partition %1").arg(partition) : "")
                        drives.push(drive.toUpperCase() + ": " + source)
                    }
                }
                const mode = value("disk-basic") === "on" ? qsTr("%1 · Disk BASIC").arg(label("disks")) : label("disks")
                return [mode, ...(drives.length ? drives : [qsTr("No drives")])]
            }
            return [qsTr("No drives")]
        }
        case "sound": {
            const chips = ["PSG"]
            if (standard === "turbor")
                chips.push("MSX-MUSIC", "MSX-MIDI")
            if (value("darky") === "on")
                chips.push(value("darky-model") === "jr" ? "Darky Jr." : "Darky")
            if (value("moonsound") === "on")
                chips.push("MoonSound")
            if (value("mp3msx") === "on")
                chips.push("MP3MSX")
            for (const key of ["scc-snatcher", "scc-sd-snatcher", "scc-expanded"])
                if (value(key) === "on")
                    chips.push(qsTranslate("MachineFields", fieldsByKey[key].Label))
            return [chips.join(" · ")]
        }
        case "network": {
            const lines = []
            if (value("ethernet") && value("ethernet") !== "off")
                lines.push([label("ethernet"), label("ethernet-connection")].filter(text => text).join(" · "))
            if (value("adapter") && value("adapter") !== "off") {
                const school = value("adapter") !== "svi"
                lines.push([label("adapter"), school ? label("role") : "",
                            label(school ? "classroom-backend" : "serial-backend")].filter(Boolean).join(" · "))
            }
            return lines.length ? lines : [qsTr("No network adapter")]
        }
        case "input":
            return ["port-1", "port-2"].map((key, port) => {
                const field = fieldsByKey[key]
                const controller = backend.controllers.find(pad => pad.Value === field?.Value)
                return qsTr("Port %1 · %2").arg(port + 1).arg(controller?.Label || field?.DeviceName || label(key))
            })
        case "media": {
            const devices = []
            if (value("disk") === "sunrise")
                devices.push(label("disk"))
            else if (value("removable-cartridge") === "on")
                devices.push(value("cartridge") ? fileName(value("cartridge")) : qsTr("Empty cartridge slot"))
            else
                devices.push(qsTranslate("MachineFields", "MegaRAM (1 MiB)"))
            if (value("cassette-deck") === "on")
                devices.push(value("tape") ? fileName(value("tape")) : qsTr("Empty cassette deck"))
            return devices
        }
        }
        return []
    }

    Rectangle {
        Layout.preferredWidth: Math.min(238, Math.max(174, page.width * 0.23))
        Layout.fillHeight: true
        color: palette.alternateBase

        Rectangle {
            width: 1
            anchors.right: parent.right
            anchors.top: parent.top
            anchors.bottom: parent.bottom
            color: page.line
        }

        ColumnLayout {
            anchors.fill: parent
            anchors.margins: 12
            spacing: 12

            TextField {
                id: search
                objectName: "machineSearch"
                Layout.fillWidth: true
                Layout.preferredHeight: 36
                leftPadding: 34
                rightPadding: 9
                placeholderText: qsTr("Find a machine")
                selectByMouse: true

                background: Rectangle {
                    radius: 7
                    color: search.palette.base
                    border.color: search.activeFocus ? search.palette.highlight : page.line
                }
                Item {
                    width: 15
                    height: 15
                    x: 11
                    anchors.verticalCenter: parent.verticalCenter
                    Accessible.ignored: true
                    Rectangle {
                        width: 11
                        height: 11
                        radius: width / 2
                        color: "transparent"
                        border.color: page.muted
                    }
                    Rectangle {
                        width: 6
                        height: 1
                        x: 8
                        y: 10
                        rotation: 45
                        color: page.muted
                    }
                }

                Keys.onDownPressed: {
                    if (page.filtered.length) {
                        machineList.forceActiveFocus()
                        page.moveSelection(machineList.currentIndex >= 0 ? 0 : 1)
                    }
                }
            }

            ListView {
                id: machineList
                objectName: "machineList"
                Layout.fillWidth: true
                Layout.fillHeight: true
                visible: page.filtered.length > 0
                clip: true
                spacing: 4
                model: page.filtered
                currentIndex: page.filtered.findIndex(entry => entry.ID === page.selectedID)
                activeFocusOnTab: true

                Keys.onUpPressed: page.moveSelection(-1)
                Keys.onDownPressed: page.moveSelection(1)
                Keys.onReturnPressed: {
                    if (currentIndex >= 0)
                        page.startOrShow()
                }
                Keys.onEnterPressed: {
                    if (currentIndex >= 0)
                        page.startOrShow()
                }

                delegate: ItemDelegate {
                    id: row
                    required property var modelData
                    width: ListView.view.width
                    implicitHeight: 60
                    padding: 8
                    highlighted: modelData.ID === page.selectedID
                    focusPolicy: Qt.NoFocus
                    readonly property var session: page.sessions[modelData.ID]?.backend
                    readonly property bool activeSession: !!session?.running
                    Accessible.name: [modelData.Name, page.roles[modelData.Role],
                                      activeSession ? (session.paused ? qsTr("Paused") : qsTr("Running")) : ""
                                     ].filter(text => text).join(" · ")
                    onClicked: {
                        page.select(modelData.ID)
                        machineList.forceActiveFocus()
                    }
                    onDoubleClicked: {
                        if (page.selectedID !== modelData.ID)
                            page.select(modelData.ID)
                        page.startOrShow()
                    }

                    background: Rectangle {
                        radius: 8
                        color: row.highlighted ? page.emphasis : row.hovered ? palette.base : "transparent"
                        border.width: row.highlighted ? 1 : 0
                        border.color: machineList.activeFocus ? palette.highlight : page.dark ? "#5374a3" : "#aac5fa"
                    }
                    contentItem: RowLayout {
                        spacing: 8
                        MachineArt {
                            subject: row.modelData.Standard
                            Layout.preferredWidth: 49
                            Layout.fillHeight: true
                        }
                        ColumnLayout {
                            Layout.fillWidth: true
                            spacing: 2
                            Label {
                                Layout.fillWidth: true
                                text: row.modelData.Name
                                textFormat: Text.PlainText
                                elide: Text.ElideRight
                                font.weight: Font.DemiBold
                            }
                            Label {
                                Layout.fillWidth: true
                                text: [page.standards[row.modelData.Standard], page.roles[row.modelData.Role]].filter(text => text).join(" · ")
                                textFormat: Text.PlainText
                                color: page.muted
                                elide: Text.ElideRight
                                font.pixelSize: 12
                            }
                        }
                        Label {
                            visible: text.length > 0
                            text: row.activeSession ? (row.session.paused ? "Ⅱ" : "▶") : row.modelData.Problem ? "!" : ""
                            color: palette.highlight
                        }
                    }
                }
                ScrollBar.vertical: ScrollBar {}
            }

            Label {
                Layout.fillWidth: true
                Layout.fillHeight: true
                visible: !page.filtered.length
                text: qsTr("No machines found")
                color: page.muted
                horizontalAlignment: Text.AlignHCenter
                wrapMode: Text.Wrap
            }

            ActionButton {
                Layout.fillWidth: true
                labelAlignment: Text.AlignLeft
                text: "＋ " + qsTr("New machine")
                palette.buttonText: page.dark ? "#91b4ff" : "#2158d5"
                objectName: "newMachine"
                onClicked: page.openDraft("")
            }
        }
    }

    ColumnLayout {
        Layout.fillWidth: true
        Layout.fillHeight: true
        Layout.minimumWidth: 0
        spacing: 0

        GridLayout {
            id: header
            visible: !!page.machine
            Layout.fillWidth: true
            Layout.margins: 12
            columns: width >= 510 ? 2 : 1
            rowSpacing: 5
            columnSpacing: 12

            RowLayout {
                Layout.fillWidth: true
                Layout.minimumWidth: 0
                spacing: 10
                MachineArt {
                    objectName: "machineHeaderArt"
                    subject: page.machine?.Standard || "msx2plus"
                    Layout.preferredWidth: 78
                    Layout.preferredHeight: 49
                }
                ColumnLayout {
                    Layout.fillWidth: true
                    Layout.minimumWidth: 0
                    spacing: 2
                    Label {
                        Layout.fillWidth: true
                        text: page.selected
                        textFormat: Text.PlainText
                        font.pixelSize: 24
                        font.weight: Font.Bold
                        elide: Text.ElideRight
                    }
                    Label {
                        Layout.fillWidth: true
                        text: [page.selected === page.standards[page.machine?.Standard] ? "" : page.standards[page.machine?.Standard],
                               page.activeProfile ? (page.activeMachine.paused ? qsTr("Paused") : qsTr("Running")) : qsTr("Powered off")
                              ].filter(Boolean).join(" · ")
                        textFormat: Text.PlainText
                        color: page.muted
                        wrapMode: Text.Wrap
                    }
                }
            }

            RowLayout {
                Layout.alignment: header.columns === 2 ? Qt.AlignRight : Qt.AlignLeft
                spacing: 6

                ActionButton {
                    objectName: "configureMachine"
                    text: qsTr("Configure")
                    onClicked: page.openDraft(page.selectedID, "edit")
                }
                ActionButton {
                    objectName: "launchMachine"
                    highlighted: true
                    text: page.activeProfile ? (page.activeMachine.paused ? qsTr("Resume") : qsTr("Open screen"))
                                             : "▶  " + qsTr("Start")
                    enabled: !!page.machine && (page.activeProfile || !page.machine.Problem)
                    onClicked: page.startOrShow()
                }
                ActionButton {
                    id: actionsButton
                    objectName: "machineActions"
                    text: "⋯"
                    Accessible.name: qsTr("Machine actions")
                    onClicked: machineActions.popup(actionsButton, actionsButton.width - machineActions.width, actionsButton.height)
                    Menu {
                        id: machineActions
                        width: Math.max(implicitWidth, 180)
                        MenuItem {
                            text: qsTr("Open machine folder")
                            onTriggered: page.machineAction("open-machine-folder")
                        }
                        MenuItem {
                            text: qsTr("Duplicate configuration")
                            onTriggered: page.openDraft(page.selectedID, "duplicate")
                        }
                        MenuItem {
                            text: qsTr("Remove")
                            enabled: !page.activeProfile
                            onTriggered: confirmRemoval.open()
                        }
                        MenuSeparator { visible: page.activeProfile }
                        MenuItem {
                            visible: page.activeProfile
                            text: qsTr("Power off")
                            onTriggered: page.powerOff(page.selectedID)
                        }
                    }
                }
            }
        }

        ScrollView {
            id: overview
            visible: !!page.machine
            Layout.fillWidth: true
            Layout.fillHeight: true
            Layout.leftMargin: 12
            Layout.rightMargin: 12
            Layout.bottomMargin: 12
            contentWidth: availableWidth
            clip: true

            ColumnLayout {
                width: overview.availableWidth
                spacing: 10

                Frame {
                    id: status
                    Layout.fillWidth: true
                    visible: message.length > 0
                    padding: 9
                    readonly property string problem: page.activeProfile ? "" : (page.machine?.Problem || "")
                    readonly property string message: page.actionError || page.storeError || page.backend.notice || problem
                    background: Rectangle { radius: 7; color: page.emphasis }

                    contentItem: RowLayout {
                        spacing: 8
                        Label {
                            visible: status.problem.length > 0
                            text: "⚠"
                            color: palette.highlight
                        }
                        Label {
                            Layout.fillWidth: true
                            text: status.message
                            textFormat: Text.PlainText
                            wrapMode: Text.Wrap
                        }
                    }
                }

                Image {
                    id: preview
                    objectName: "machinePreview"
                    Layout.fillWidth: true
                    Layout.preferredHeight: Math.max(106, Math.min(174, page.height * 0.29))
                    source: page.activeProfile ? page.activeMachine.previewUrl : ""
                    visible: preview.status === Image.Ready
                    fillMode: Image.PreserveAspectFit
                    cache: false
                    Accessible.name: qsTr("Last screen image")
                }

                GridLayout {
                    Layout.fillWidth: true
                    columns: width >= 550 ? 2 : 1
                    columnSpacing: 10
                    rowSpacing: 10

                    Repeater {
                        model: page.groups
                        delegate: Frame {
                            id: componentCard
                            required property var modelData
                            Layout.fillWidth: true
                            Layout.fillHeight: true
                            Layout.minimumWidth: 0
                            Layout.preferredWidth: 1
                            Layout.minimumHeight: 75
                            padding: 10
                            background: Rectangle {
                                radius: 8
                                color: palette.base
                                border.color: page.line
                            }

                            contentItem: RowLayout {
                                spacing: 10
                                MachineArt {
                                    subject: componentCard.modelData.key === "storage" ? page.storageArt : componentCard.modelData.icon
                                    Layout.preferredWidth: 48
                                    Layout.preferredHeight: 48
                                    Layout.alignment: Qt.AlignVCenter
                                }
                                ColumnLayout {
                                    Layout.fillWidth: true
                                    Layout.minimumWidth: 0
                                    spacing: 3
                                    Label {
                                        Layout.fillWidth: true
                                        text: componentCard.modelData.title
                                        font.weight: Font.DemiBold
                                        wrapMode: Text.Wrap
                                    }
                                    Label {
                                        Layout.fillWidth: true
                                        text: page.summary(componentCard.modelData.key).filter(text => text).join("\n")
                                        textFormat: Text.PlainText
                                        color: page.muted
                                        wrapMode: Text.Wrap
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }

        Item { Layout.fillHeight: true; visible: !page.machine }

        Label {
            Layout.fillWidth: true
            Layout.margins: 18
            visible: !page.machine && text.length > 0
            text: page.actionError || page.storeError
            textFormat: Text.PlainText
            wrapMode: Text.Wrap
        }
    }

    MachineSettings {
        id: editor
        backend: page.backend
        transientParent: page.Window.window
        creating: !page.draft?.ID
        machineName: page.draft?.Name || ""
        groups: page.groups
        fields: page.draft?.Fields || []
        soundFonts: page.draft?.SoundFonts || []
        ethernetForwards: page.draft?.EthernetForwards || []
        maxSoundFonts: page.draft?.MaxSoundFonts ?? 0
        maxBankOffset: page.draft?.MaxBankOffset ?? 0
        activeProfile: !creating && page.activeProfile
        saveField: (key, value, deviceName = "") => {
            const response = page.backend.desktop("machine-draft-field", key, value, deviceName)
            if (response.Profile)
                page.draft = response.Profile
            return response
        }
        resolveCompatibility: (action, choice, path = "") => {
            const response = page.backend.desktop("machine-draft-compatibility-" + action, String(choice), path, "")
            if (response.Profile)
                page.draft = response.Profile
            return response
        }
        saveDrive: (key, path, source) => {
            const response = page.backend.desktop("machine-draft-drive", key, path, source)
            if (response.Profile)
                page.draft = response.Profile
            return response
        }
        diskImageAction: (action, key, path, plan, done) => {
            const result = page.backend.desktop(action, key, path, JSON.stringify(plan))
            if (result.Pending)
                page.diskJob = { readOnly: action === "machine-draft-image-layout", done: done }
            else
                done(result)
        }
        cancelDiskRead: () => {
            if (page.diskJob?.readOnly) {
                page.backend.desktop("machine-draft-disk-cancel-read", "", "", "")
                page.diskJob = null
            }
        }
        saveMachine: name => page.finishDraft(name)
        localPath: url => page.backend.localPath(url)
        cancelMachine: (action = "") => {
            if (page.draft === null)
                return ({})
            const result = page.backend.desktop(action === "trash" ? "machine-draft-trash" : "machine-draft-cancel", action, "", "")
            if (!result.Error && !result.Folder)
                page.draft = null
            return result
        }
    }

    ConfirmationDialog {
        id: confirmRemoval
        anchors.centerIn: Overlay.overlay
        width: Math.min(380, page.width - 24)
        title: qsTr("Remove machine")
        standardButtons: Dialog.Ok | Dialog.Cancel
        onAccepted: page.machineAction("remove")
        Label {
            Layout.fillWidth: true
            text: qsTr("Move the folder for %1 to the Trash?").arg(page.selected)
            textFormat: Text.PlainText
            wrapMode: Text.Wrap
            Layout.minimumWidth: 0
        }
    }
}
