import QtQuick
import QtQuick.Controls
import QtQuick.Dialogs
import QtQuick.Layouts

ApplicationWindow {
    id: window
    width: 1000
    height: 680
    minimumWidth: 640
    minimumHeight: 420
    visible: true
    title: "VSXNova"
    font.pixelSize: 14

    property var sessions: ({})
    property bool shuttingDown: false

    onClosing: close => {
        if (machines.writingDisk) {
            close.accepted = false
            return
        }
        shuttingDown = true
        for (const session of Object.values(sessions))
            session.stop()
    }

    function launchSession(id, cli = false) {
        const existing = sessions[id]
        if (existing && existing.backend.running) {
            existing.showScreen()
            return true
        }
        const backend = desktop.startSession(id, cli)
        if (!backend) {
            if (!cli) {
                const missing = desktop.desktop("machine-launch-rom", "", "", "").ROM
                if (missing) {
                    settings.open()
                    settings.retryID = id
                    settings.error = qsTranslate("MachineSettings", "This configuration needs %1.").arg(missing.Path)
                }
            }
            return false
        }
        const session = sessionWindow.createObject(window, {backend, profileID: id, screen: window.screen})
        if (!session) {
            backend.stop()
            desktop.releaseSession(backend)
            return false
        }
        sessions = Object.assign({}, sessions, { [id]: session })
        return true
    }

    function sessionStopped(session) {
        if (shuttingDown)
            return
        if (sessions[session.profileID] === session) {
            const remaining = Object.assign({}, sessions)
            delete remaining[session.profileID]
            sessions = remaining
            if (session.backend.notice)
                machines.actionError = session.backend.notice
        }
        session.destroy()
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        ToolBar {
            Layout.fillWidth: true
            implicitHeight: 42
            leftPadding: 10
            rightPadding: 6

            contentItem: RowLayout {
                Label {
                    Layout.fillWidth: true
                    text: qsTr("Machine")
                    font.weight: Font.DemiBold
                }
                ToolbarButton {
                    objectName: "machineSettingsMenu"
                    symbol: ToolbarIcon.Settings
                    text: qsTr("Settings")
                    onClicked: settings.open()
                }
            }
        }

        MachinePage {
            id: machines
            Layout.fillWidth: true
            Layout.fillHeight: true
            backend: desktop
            sessions: window.sessions
            dark: Application.styleHints.colorScheme === Qt.Dark
            onLaunch: machineId => window.launchSession(machineId)
            onShowScreen: machineId => {
                const session = window.sessions[machineId]
                if (session && session.backend.setPaused(false))
                    session.showScreen()
            }
            onPowerOff: machineId => window.sessions[machineId]?.stop()
            Component.onCompleted: refresh()
        }
    }

    Component {
        id: sessionWindow
        SessionWindow {
            id: machineWindow
            onStopped: window.sessionStopped(machineWindow)
            onMediaProfileChanged: {
                if (machineWindow.profileID && machines.selectedID === machineWindow.profileID)
                    machines.loadProfile()
            }
        }
    }

    SettingsWindow {
        id: settings
        objectName: "applicationSettings"
        transientParent: window
        title: qsTr("Settings")
        confirmChanges: true

        property string defaultMachinesDirectory: ""
        property string defaultROMDirectory: ""
        property string retryID: ""
        property string initialROMDirectory: ""
        property string error: ""
        property string regionError: ""
        property var regionFields: []
        height: 480
        canConfirm: !settingsROM.busy && (!retryID || romDirectory.text.trim() !== initialROMDirectory)

        function changeRegion(key, value) {
            const result = desktop.desktop("settings-draft-region", key, value, "")
            regionError = result.Error || ""
            error = regionError
            if (!error)
                regionFields = result.RegionFields || []
        }

        function loadPreferences() {
            const preferences = desktop.desktop("settings-draft", "", "", "")
            language.currentIndex = Math.max(0, language.indexOfValue(preferences.Language || "system"))
            machinesDirectory.text = preferences.MachinesDirectory || ""
            defaultMachinesDirectory = preferences.DefaultMachinesDirectory || ""
            initialROMDirectory = preferences.ROMDirectory || ""
            romDirectory.text = initialROMDirectory
            defaultROMDirectory = preferences.DefaultROMDirectory || ""
            regionFields = preferences.RegionFields || []
        }

        onConfirmed: {
            if (regionError) {
                error = regionError
                return
            }
            const machinesPath = machinesDirectory.text.trim()
            const romPath = romDirectory.text.trim()
            const result = desktop.applySettings(machinesPath === defaultMachinesDirectory ? "" : machinesPath,
                                                 romPath === defaultROMDirectory ? "" : romPath)
            error = result.Error || ""
            if (!error) {
                const retry = retryID
                machines.refresh()
                close()
                if (retry)
                    Qt.callLater(window.launchSession, retry)
            }
        }

        onOpening: {
            error = ""
            regionError = ""
            settingsTabs.currentIndex = 0
            loadPreferences()
            settingsScroll.contentItem.contentY = 0
        }
        onClosing: {
            settingsROM.cancel()
            retryID = ""
            desktop.desktop("settings-draft-cancel", "", "", "")
        }

        body: ScrollView {
            id: settingsScroll
            clip: true
            contentWidth: availableWidth

            ColumnLayout {
                width: settingsScroll.availableWidth
                spacing: 10
                TabBar {
                    id: settingsTabs
                    Layout.fillWidth: true
                    TabButton { text: qsTranslate("MachineSettings", "General") }
                    TabButton { text: qsTranslate("MachineSettings", "Language and region") }
                }
                ColumnLayout {
                    Layout.fillWidth: true
                    visible: settingsTabs.currentIndex === 0
                    spacing: 10
                    SettingsFrame {
                        RowLayout {
                            Layout.fillWidth: true
                            Label { text: qsTr("Interface language") }
                            ComboBox {
                                id: language
                                Layout.fillWidth: true
                                Accessible.name: qsTr("Interface language")
                                textRole: "label"
                                valueRole: "code"
                                model: [
                                    { code: "system", label: qsTr("System language") },
                                    { code: "en", label: "English" },
                                    { code: "be", label: "Беларуская" },
                                    { code: "de", label: "Deutsch" },
                                    { code: "fr", label: "Français" },
                                    { code: "it", label: "Italiano" },
                                    { code: "ru", label: "Русский" },
                                    { code: "uk", label: "Українська" }
                                ]
                                onActivated: {
                                    const result = desktop.stageSettingsLanguage(currentValue)
                                    settings.error = result.Error || ""
                                    if (!settings.error)
                                        settings.regionFields = result.RegionFields || []
                                }
                            }
                        }
                    }
                    SettingsFrame {
                        Label { text: qsTr("Machines folder") }
                        RowLayout {
                            Layout.fillWidth: true
                            TextField {
                                id: machinesDirectory
                                objectName: "machinesDirectory"
                                Layout.fillWidth: true
                                Layout.minimumWidth: 0
                                selectByMouse: true
                                Accessible.name: qsTr("Machines folder")
                            }
                            ActionButton {
                                text: qsTr("Browse…")
                                onClicked: {
                                    machinesPicker.currentFolder = desktop.folderUrl(machinesDirectory.text.trim())
                                    machinesPicker.open()
                                }
                            }
                            ActionButton {
                                text: qsTr("Default")
                                enabled: machinesDirectory.text !== settings.defaultMachinesDirectory
                                onClicked: machinesDirectory.text = settings.defaultMachinesDirectory
                            }
                        }
                        Label { text: qsTranslate("MachineFields", "ROM folder") }
                        RowLayout {
                            Layout.fillWidth: true
                            TextField {
                                id: romDirectory
                                enabled: !settingsROM.busy
                                objectName: "romDirectory"
                                Layout.fillWidth: true
                                Layout.minimumWidth: 0
                                selectByMouse: true
                                Accessible.name: qsTranslate("MachineFields", "ROM folder")
                            }
                            ActionButton {
                                text: qsTr("Browse…")
                                enabled: !settingsROM.busy
                                onClicked: {
                                    romPicker.currentFolder = desktop.folderUrl(romDirectory.text.trim())
                                    romPicker.open()
                                }
                            }
                            ActionButton {
                                text: qsTr("Default")
                                enabled: !settingsROM.busy && romDirectory.text !== settings.defaultROMDirectory
                                onClicked: romDirectory.text = settings.defaultROMDirectory
                            }
                        }
                        ROMDownload {
                            id: settingsROM
                            Layout.fillWidth: true
                            backend: desktop
                            onFinished: result => {
                                settings.error = result.Error || ""
                                if (result.ROMDirectory) {
                                    romDirectory.text = result.ROMDirectory
                                    romDirectory.cursorPosition = romDirectory.length
                                }
                            }
                        }
                    }
                }
                RegionSettings {
                    visible: settingsTabs.currentIndex === 1
                    fields: settings.regionFields
                    error: settings.error
                    backend: desktop
                    diagramAction: "settings-draft-keyboard"
                    dialogParent: Overlay.overlay
                    commitOnBlur: true
                    onChanged: (key, value) => settings.changeRegion(key, value)
                    onFailed: message => settings.error = message
                }
                Label {
                    Layout.fillWidth: true
                    visible: text.length > 0
                    text: settings.error
                    textFormat: Text.PlainText
                    wrapMode: Text.Wrap
                }
            }
        }

        FolderDialog {
            id: machinesPicker
            parentWindow: settings
            title: qsTr("Machines folder")
            onAccepted: machinesDirectory.text = desktop.localPath(selectedFolder)
        }

        FolderDialog {
            id: romPicker
            parentWindow: settings
            title: qsTranslate("MachineFields", "ROM folder")
            onAccepted: romDirectory.text = desktop.localPath(selectedFolder)
        }
    }
}
