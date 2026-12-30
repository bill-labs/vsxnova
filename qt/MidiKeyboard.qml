pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls

FocusScope {
    id: keyboard
    objectName: "midiKeyboard"
    required property var sendNote
    required property var releaseNotes
    required property var physicalStep
    required property color accent
    property int octave: 4
    property int velocity: 96
    property var sources: ({})
    property var held: ({})
    readonly property var whiteNotes: [0, 2, 4, 5, 7, 9, 11, 12, 14, 16, 17, 19, 21, 23]
    readonly property var blackNotes: [1, 3, 6, 8, 10, 13, 15, 18, 20, 22]
    readonly property var blackAfter: [0, 1, 3, 4, 5, 7, 8, 10, 11, 12]
    readonly property var computerKeys: [
        Qt.Key_Z, Qt.Key_S, Qt.Key_X, Qt.Key_D, Qt.Key_C, Qt.Key_V,
        Qt.Key_G, Qt.Key_B, Qt.Key_H, Qt.Key_N, Qt.Key_J, Qt.Key_M,
        Qt.Key_Q, Qt.Key_2, Qt.Key_W, Qt.Key_3, Qt.Key_E, Qt.Key_R,
        Qt.Key_5, Qt.Key_T, Qt.Key_6, Qt.Key_Y, Qt.Key_7, Qt.Key_U
    ]
    readonly property int firstNote: (octave + 1) * 12
    readonly property var computerLabels: computerKeys.map(key => String.fromCharCode(key))

    implicitHeight: 70
    activeFocusOnTab: true
    Accessible.name: qsTr("Piano keyboard")
    onEnabledChanged: if (!enabled) releaseAll()
    onVisibleChanged: if (!visible) releaseAll()
    onActiveFocusChanged: if (!activeFocus) releaseAll()
    onOctaveChanged: releaseAll()

    function moveNote(source, step) {
        const pitch = step < 0 ? -1 : firstNote + step
        const previous = sources[source]
        if (pitch === previous)
            return
        const notes = Object.assign({}, held)
        const inputs = Object.assign({}, sources)
        if (previous !== undefined) {
            notes[previous]--
            if (!notes[previous]) {
                delete notes[previous]
                sendNote(previous, 0)
            }
            delete inputs[source]
        }
        if (enabled && pitch >= 0 && pitch < 128 && (notes[pitch] || sendNote(pitch, velocity))) {
            notes[pitch] = (notes[pitch] || 0) + 1
            inputs[source] = pitch
        }
        held = notes
        sources = inputs
    }

    function releaseAll() {
        if (Object.keys(sources).length)
            releaseNotes()
        sources = ({})
        held = ({})
    }

    function stepAt(x, y) {
        if (x < 0 || y < 0 || x >= keys.width || y >= keys.height)
            return -1
        const position = x / keys.keyWidth
        const right = Math.round(position)
        if (y < keys.height * keys.blackLength && Math.abs(position - right) < keys.blackWidth / 2) {
            const index = blackAfter.indexOf(right - 1)
            if (index >= 0)
                return blackNotes[index]
        }
        return whiteNotes[Math.floor(position)]
    }

    Keys.onPressed: event => {
        if (event.modifiers & (Qt.ControlModifier | Qt.AltModifier | Qt.MetaModifier))
            return
        const physical = event.nativeScanCode ? physicalStep(event.nativeScanCode) : -1
        const step = physical >= 0 ? physical : computerKeys.indexOf(event.key)
        if (step < 0)
            return
        if (!event.isAutoRepeat)
            moveNote("key" + (event.nativeScanCode || event.key), step)
        event.accepted = true
    }
    Keys.onReleased: event => {
        const source = "key" + (event.nativeScanCode || event.key)
        if (!event.isAutoRepeat && sources[source] !== undefined) {
            moveNote(source, -1)
            event.accepted = true
        }
    }

    Rectangle {
        id: keys
        anchors.fill: parent
        color: "#34383f"
        radius: 5
        clip: true
        readonly property real keyWidth: width / keyboard.whiteNotes.length
        readonly property real blackWidth: 0.55
        readonly property real blackLength: 0.62
        Repeater {
            model: keyboard.whiteNotes
            Rectangle {
                id: whiteKey
                required property int index
                required property int modelData
                readonly property bool playable: keyboard.firstNote + modelData <= 127
                readonly property bool sounding: !!keyboard.held[keyboard.firstNote + modelData]
                readonly property bool showBinding: keyboard.activeFocus && playable

                x: index * keys.keyWidth
                y: sounding ? 2 : 0
                width: keys.keyWidth - 1
                height: keys.height - 1 - y
                radius: 2
                gradient: Gradient {
                    GradientStop {
                        position: 0
                        color: whiteKey.sounding ? Qt.tint("#eceef2", Qt.alpha(keyboard.accent, 0.40))
                              : whiteKey.playable ? "#e4e6eb" : "#acb0b8"
                    }
                    GradientStop {
                        position: 0.28
                        color: whiteKey.sounding ? Qt.tint("#ffffff", Qt.alpha(keyboard.accent, 0.52))
                              : whiteKey.playable ? "#fdfdfd" : "#c2c6cd"
                    }
                    GradientStop {
                        position: 1
                        color: whiteKey.sounding ? Qt.tint("#e7ebf2", Qt.alpha(keyboard.accent, 0.49))
                              : whiteKey.playable ? "#f0f1f3" : "#b9bdc5"
                    }
                }
                Rectangle {
                    anchors.bottom: parent.bottom
                    x: 1
                    width: parent.width - 2
                    height: whiteKey.sounding ? 1 : 3
                    radius: 1
                    color: whiteKey.sounding ? keyboard.accent : "#c7cad0"
                }
                Label {
                    anchors.horizontalCenter: parent.horizontalCenter
                    y: parent.height - (whiteKey.modelData % 12 === 0 ? 32 : 20)
                    visible: whiteKey.showBinding
                    text: keyboard.computerLabels[whiteKey.modelData]
                    font.pixelSize: 11
                    font.bold: true
                    color: "#263340"
                }
                Label {
                    anchors.horizontalCenter: parent.horizontalCenter
                    anchors.bottom: parent.bottom
                    anchors.bottomMargin: 5
                    visible: whiteKey.modelData % 12 === 0
                    text: "C" + (keyboard.octave + Math.floor(whiteKey.modelData / 12))
                    font.pixelSize: 10
                    color: "#435061"
                }
            }
        }
        Repeater {
            model: keyboard.blackNotes
            Item {
                id: blackKey
                required property int index
                required property int modelData
                readonly property bool playable: keyboard.firstNote + modelData <= 127
                readonly property bool sounding: !!keyboard.held[keyboard.firstNote + modelData]
                x: (keyboard.blackAfter[index] + 1 - keys.blackWidth / 2) * keys.keyWidth
                width: keys.keyWidth * keys.blackWidth
                height: keys.height * keys.blackLength
                Rectangle {
                    x: -1
                    y: 1
                    width: parent.width + 2
                    height: parent.height
                    radius: 3
                    color: "#2b111922"
                }
                Rectangle {
                    id: blackFace
                    width: parent.width
                    y: blackKey.sounding ? 2 : 0
                    height: parent.height - y
                    radius: 3
                    border.color: "#1c2028"
                    gradient: Gradient {
                        GradientStop {
                            position: 0
                            color: blackKey.sounding ? Qt.tint("#2b343f", Qt.alpha(keyboard.accent, 0.60))
                                  : blackKey.playable ? "#313740" : "#626871"
                        }
                        GradientStop {
                            position: 0.82
                            color: blackKey.sounding ? Qt.tint("#222933", Qt.alpha(keyboard.accent, 0.83))
                                  : blackKey.playable ? "#20252d" : "#4b515a"
                        }
                        GradientStop {
                            position: 1
                            color: blackKey.sounding ? keyboard.accent : "#383e48"
                        }
                    }
                    Label {
                        anchors.horizontalCenter: parent.horizontalCenter
                        anchors.bottom: parent.bottom
                        anchors.bottomMargin: 4
                        visible: keyboard.activeFocus && blackKey.playable
                        text: keyboard.computerLabels[blackKey.modelData]
                        font.pixelSize: 10
                        font.bold: true
                        color: "#ffffff"
                    }
                }
            }
        }
        MouseArea {
            anchors.fill: parent
            cursorShape: Qt.PointingHandCursor
            onPressed: mouse => {
                keyboard.forceActiveFocus(Qt.MouseFocusReason)
                keyboard.moveNote("pointer", keyboard.stepAt(mouse.x, mouse.y))
            }
            onPositionChanged: mouse => {
                if (pressed)
                    keyboard.moveNote("pointer", keyboard.stepAt(mouse.x, mouse.y))
            }
            onReleased: keyboard.moveNote("pointer", -1)
            onCanceled: keyboard.moveNote("pointer", -1)
        }
        Rectangle {
            anchors.fill: parent
            color: "transparent"
            radius: 5
            border.width: 1
            border.color: keyboard.activeFocus ? keyboard.accent : "#424953"
        }
    }
}
