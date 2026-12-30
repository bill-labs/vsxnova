import QtQuick
import QtQuick.Shapes

Item {
    id: glyph

    // The values match the columns of the original toolbar sprite.
    enum Symbol {
        Back = 1, Reload = 4, More = 8, Open = 9, Disk = 15,
        Pause = 21, FullScreen = 22, Windowed = 23, Mouse = 24, Settings = 25,
        // Reading order in the session atlas.
        SessionBack, Play, SessionPause, Restart,
        SessionMedia, SessionFolder, SessionDiskbox, SessionSettings,
        Expand, Collapse, SessionScreen, SessionWindowed,
        Power, Pointer, Locked, Warning,
        Eject, Cassette, HardDisk, Rewind, MIDI,
        Record, StopRecording, Teacher, Student, Cartridge, VideoV9958, VideoV9990, Info
    }

    required property int symbol
    required property color ink
    readonly property bool cartridge: symbol === ToolbarIcon.Cartridge
    readonly property bool lineIcon: symbol === ToolbarIcon.Settings
    readonly property int sessionIndex: symbol - ToolbarIcon.SessionBack
    readonly property bool lightInk: ink.hslLightness > 0.55
    readonly property bool recordingIcon: symbol === ToolbarIcon.Record || symbol === ToolbarIcon.StopRecording
    readonly property bool infoIcon: symbol === ToolbarIcon.Info
    readonly property bool expansionVideo: symbol === ToolbarIcon.VideoV9990
    readonly property bool videoIcon: expansionVideo || symbol === ToolbarIcon.VideoV9958
    // Reading order in the 36 px device atlas.
    readonly property int deviceIndex: [ToolbarIcon.SessionMedia, ToolbarIcon.HardDisk,
        ToolbarIcon.SessionFolder, ToolbarIcon.Cassette, ToolbarIcon.MIDI, ToolbarIcon.Pointer,
        ToolbarIcon.Teacher, ToolbarIcon.Student].indexOf(symbol)
    implicitWidth: 18
    implicitHeight: 18
    Image {
        anchors.fill: parent
        source: glyph.lineIcon || glyph.recordingIcon || glyph.videoIcon || glyph.infoIcon ? "" : glyph.cartridge ? "qrc:/art/cartridge-icon.png"
                : glyph.deviceIndex >= 0 ? "qrc:/art/status-devices.png"
                : glyph.sessionIndex >= 0 ? "qrc:/art/session-icons.png" : "qrc:/art/toolbar-icons.png"
        sourceClipRect: glyph.cartridge ? Qt.rect(0, 0, 36, 36) : glyph.deviceIndex >= 0
            ? Qt.rect(glyph.deviceIndex % 4 * 36, Math.floor(glyph.deviceIndex / 4) * 36, 36, 36)
            : glyph.sessionIndex >= 0
            ? Qt.rect(glyph.sessionIndex % 4 * 96,
                      (Math.floor(glyph.sessionIndex / 4) + (glyph.lightInk ? 5 : 0)) * 96, 96, 96)
            : Qt.rect(glyph.symbol * 64, glyph.lightInk ? 64 : 0, 64, 64)
        fillMode: Image.PreserveAspectFit
        smooth: true
    }

    Item {
        anchors.centerIn: parent
        width: 18
        height: 18
        scale: Math.min(glyph.width, glyph.height) / width
        visible: glyph.videoIcon

        Rectangle {
            x: 7; y: 12; width: 4; height: 4
            color: "#797e87"
            border.color: "#343441"
        }
        Rectangle {
            x: 4; y: 15; width: 10; height: 2; radius: 1
            color: "#a7a5a2"
            border.color: "#343441"
        }
        Rectangle {
            x: 1; y: 2; width: 16; height: 12; radius: 2
            color: "#a7a5a2"
            border.color: "#343441"

            Rectangle {
                x: 2; y: 2; width: 12; height: 8; radius: 1
                color: glyph.expansionVideo ? "#e8b56e" : "#76c9cb"
                border.color: "#343441"
            }
        }
        Rectangle {
            visible: glyph.expansionVideo
            x: 10; y: 10; width: 8; height: 7; radius: 1
            color: "#c39762"
            border.color: "#343441"

            Rectangle {
                anchors.centerIn: parent
                width: 4; height: 3
                color: "#343441"
            }
        }
    }

    Rectangle {
        visible: glyph.recordingIcon
        anchors.centerIn: parent
        width: 10
        height: 10
        radius: glyph.symbol === ToolbarIcon.Record ? width / 2 : 1
        color: glyph.lightInk ? "#ff817c" : "#c62828"
    }

    Rectangle {
        visible: glyph.infoIcon
        anchors.centerIn: parent
        width: 18
        height: width
        radius: width / 2
        border.width: 2
        border.color: glyph.ink
        color: "transparent"

        Rectangle {
            x: 8; y: 4; width: 2; height: 2; radius: 1
            color: glyph.ink
        }
        Rectangle {
            x: 8; y: 8; width: 2; height: 6; radius: 1
            color: glyph.ink
        }
    }

    Shape {
        visible: glyph.lineIcon
        anchors.centerIn: parent
        width: 24
        height: 24
        scale: Math.min(glyph.width, glyph.height) / 24

        ShapePath {
            strokeColor: glyph.ink
            strokeWidth: 1.8
            capStyle: ShapePath.RoundCap
            joinStyle: ShapePath.RoundJoin
            fillColor: "transparent"

            PathSvg {
                path: "M10 3h4l.6 2.7 1.6.9 2.6-.8 2 3.4-1.9 1.9v1.8l1.9 1.9-2 3.4-2.6-.8-1.6.9-.6 2.7h-4l-.6-2.7-1.6-.9-2.6.8-2-3.4 1.9-1.9v-1.8L3.2 9.2l2-3.4 2.6.8 1.6-.9z M15 12a3 3 0 1 0-6 0 3 3 0 1 0 6 0"
            }
        }
    }
}
