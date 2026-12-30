import QtQuick

Image {
    id: art
    required property string subject
    readonly property int device: ["cpu", "display", "drive", "sound", "network", "input", "floppy", "folder"].indexOf(subject)

    source: device < 0 ? "art/machines.png" : "art/devices.png"
    // The source rectangles select the artwork and leave transparent padding around it.
    sourceClipRect: {
        if (device >= 0)
            return Qt.rect(384 * (device % 4), device < 4 ? 110 : 544, 384, 378)
        switch (subject) {
        case "turbor": return Qt.rect(30, 1026, 964, 480)
        case "msx2": return Qt.rect(30, 539, 964, 476)
        default: return Qt.rect(30, 76, 964, 449)
        }
    }
    fillMode: Image.PreserveAspectFit
    mipmap: true
    Accessible.ignored: true
}
