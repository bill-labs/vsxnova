import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ColumnLayout {
    id: download

    required property var backend
    property string choice: ""
    readonly property bool busy: poll.running
    signal finished(var result)

    function cancel() {
        if (busy) {
            poll.stop()
            backend.desktop("rom-download-cancel", "", "", "")
        }
    }

    Label {
        Layout.fillWidth: true
        text: qsTranslate("MachineSettings", "ROM collection %1 · %2 MB · %3").arg("v0.1.0-alpha.1").arg("2.95").arg("github.com/bill-labs/vsxnova-roms")
        wrapMode: Text.WrapAnywhere
    }
    ActionButton {
        objectName: "downloadROMCollection"
        enabled: !download.busy
        text: qsTranslate("MachineSettings", "Download ROM collection")
        onClicked: {
            const result = download.backend.desktop("rom-download-start", download.choice, "", "")
            progress.value = 0
            if (result.Pending) {
                progress.to = result.Total
                poll.start()
            }
            download.finished(result)
        }
    }
    ProgressBar {
        id: progress
        Layout.fillWidth: true
        visible: download.busy
        Accessible.name: qsTranslate("MachineSettings", "Downloading ROM collection…")
    }
    Timer {
        id: poll
        interval: 150
        repeat: true
        onTriggered: {
            const result = download.backend.desktop("rom-download-result", "", "", "")
            if (result.Pending) {
                progress.value = result.Bytes || 0
            } else {
                stop()
                download.finished(result)
            }
        }
    }
}
