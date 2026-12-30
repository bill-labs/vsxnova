pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import VSXNova

ColumnLayout {
    id: diagnostics
    required property Machine backend
    required property bool monitoring
    property var snapshot: ({})
    property bool silenceError: false

    onMonitoringChanged: {
        backend.setMIDIMetering(monitoring)
        snapshot = monitoring ? backend.midiDiagnostics() : ({})
        silenceError = false
    }

    Timer {
        interval: 80
        repeat: true
        running: diagnostics.monitoring
        onTriggered: diagnostics.snapshot = diagnostics.backend.midiDiagnostics()
    }

    RowLayout {
        Layout.fillWidth: true
        Label {
            objectName: "midiVoiceCount"
            Layout.fillWidth: true
            text: qsTr("Voices %1 / %2").arg(diagnostics.snapshot.voices ?? "—")
                                      .arg(diagnostics.snapshot.polyphony ?? "—")
        }
        Label {
            text: diagnostics.snapshot.rate ? qsTr("%1 Hz").arg(diagnostics.snapshot.rate) : ""
        }
        ActionButton {
            objectName: "midiSilence"
            enabled: diagnostics.snapshot.rate > 0 && !diagnostics.backend.paused
            text: qsTr("All Sound Off")
            onClicked: diagnostics.silenceError = !diagnostics.backend.silenceMIDI()
        }
    }
    Label {
        Layout.fillWidth: true
        visible: diagnostics.silenceError
        wrapMode: Text.Wrap
        text: qsTr("Could not queue All Sound Off.")
    }

    component ChannelMeter: RowLayout {
        id: meter
        required property string channel
        required property string signalName
        required property var peak
        readonly property real decibels: peak > 0 ? 20 * Math.log10(peak) : -Infinity

        Label { text: meter.channel }
        ProgressBar {
            Layout.fillWidth: true
            Accessible.name: qsTr("%1, channel %2").arg(meter.signalName).arg(meter.channel)
            from: -60
            to: 0
            value: Math.min(0, Math.max(-60, meter.decibels))
        }
        Label {
            Layout.preferredWidth: 81
            horizontalAlignment: Text.AlignRight
            text: meter.peak === undefined ? "—"
                : qsTr("%1 dBFS").arg(meter.peak > 0 ? meter.decibels.toLocaleString(Qt.locale(), "f", 1) : "−∞")
        }
    }

    component StereoMeter: ColumnLayout {
        id: levels
        required property string caption
        required property var peaks
        spacing: 2

        Label { Layout.fillWidth: true; text: levels.caption; font.bold: true }
        Repeater {
            model: ["L", "R"]
            delegate: ChannelMeter {
                required property string modelData
                required property int index
                channel: modelData
                signalName: levels.caption
                peak: levels.peaks?.[index]
                Layout.fillWidth: true
            }
        }
    }

    GridLayout {
        Layout.fillWidth: true
        Layout.bottomMargin: 6
        columns: width >= 480 ? 2 : 1
        columnSpacing: 14
        rowSpacing: 8
        StereoMeter {
            objectName: "midiFluidSynthMeter"
            Layout.fillWidth: true
            caption: qsTr("FluidSynth before fader")
            peaks: diagnostics.snapshot.levels?.fluidSynth
        }
        StereoMeter {
            objectName: "midiOutputMeter"
            Layout.fillWidth: true
            caption: qsTr("Mix after limiter")
            peaks: diagnostics.snapshot.levels?.output
        }
    }

    component NumberCell: Label {
        required property real columnWidth
        Layout.minimumWidth: columnWidth
        Layout.preferredWidth: columnWidth
        horizontalAlignment: Text.AlignRight
    }

    RowLayout {
        Layout.fillWidth: true
        spacing: 12
        Label { id: channelHeader; text: qsTr("Channel"); font.bold: true }
        Label { id: voicesHeader; text: qsTr("Voices"); font.bold: true }
        Label { id: bankHeader; text: qsTr("Bank"); font.bold: true }
        Label { id: programHeader; text: qsTr("Program"); font.bold: true }
        Label { Layout.fillWidth: true; text: qsTr("Instrument"); font.bold: true }
    }
    Repeater {
        model: 16
        delegate: RowLayout {
            id: row
            required property int index
            readonly property var channel: diagnostics.snapshot.channels?.[index]
            Layout.fillWidth: true
            spacing: 12

            NumberCell { columnWidth: channelHeader.implicitWidth; text: row.index + 1 }
            NumberCell {
                objectName: "midiChannelVoices-" + row.index
                columnWidth: voicesHeader.implicitWidth
                font.bold: row.channel?.voices > 0
                text: row.channel?.voices ?? "—"
            }
            NumberCell {
                columnWidth: bankHeader.implicitWidth
                text: row.channel?.bank >= 0 ? row.channel.bank : "—"
            }
            NumberCell {
                columnWidth: programHeader.implicitWidth
                text: row.channel?.program >= 0 ? row.channel.program : "—"
            }
            Label {
                id: instrument
                objectName: "midiChannelPreset-" + row.index
                Layout.fillWidth: true
                elide: Text.ElideRight
                textFormat: Text.PlainText
                text: row.channel?.preset || "—"
                ToolTip.visible: instrument.truncated && instrumentHover.hovered
                ToolTip.text: instrument.text
                HoverHandler { id: instrumentHover }
            }
        }
    }
}
