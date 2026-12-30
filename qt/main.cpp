#include "libvsxnova-qt.h"
#include "gamepad_input.h"
#include "guest_playback.h"
#include "guest_video.h"
#include "host_layout.h"
#include "pointer_capture.h"

#include <QApplication>
#include <QAudioDevice>
#include <QAudioSink>
#include <QByteArray>
#include <QCoreApplication>
#include <QDesktopServices>
#include <QDir>
#include <QElapsedTimer>
#include <QFile>
#include <QFileDialog>
#include <QFileInfo>
#include <QGuiApplication>
#include <QImage>
#include <QIODevice>
#include <QJsonDocument>
#include <QKeyEvent>
#include <QLibraryInfo>
#include <QLocale>
#include <QMap>
#include <QMediaDevices>
#include <QMouseEvent>
#include <QQmlApplicationEngine>
#include <QQmlContext>
#include <QQuickImageProvider>
#include <QQuickItem>
#include <QStandardPaths>
#include <QStringList>
#include <QQuickWindow>
#include <QScreen>
#include <QSettings>
#include <QThread>
#include <QTimer>
#include <QtMath>
#include <QTimeZone>
#include <QTranslator>
#include <QUrl>

#include <algorithm>
#include <array>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <ctime>
#include <memory>
#include <utility>

static QAudioFormat stereoFormat(const QAudioDevice &device)
{
    if (device.isNull())
        return {};
    const int preferredRate = device.preferredFormat().sampleRate();
    QAudioFormat format;
    format.setChannelCount(2);
    // Enumerate the core's rates with the device's preferred rate first.
    for (bool preferred : {true, false}) {
        for (int i = 0, rate; (rate = msxAudioRate(i)) != 0; ++i) {
            if ((rate == preferredRate) != preferred)
                continue;
            format.setSampleRate(rate);
            for (auto encoding : {QAudioFormat::Float, QAudioFormat::Int16}) {
                format.setSampleFormat(encoding);
                if (device.isFormatSupported(format))
                    return format;
            }
        }
    }
    return {};
}

class SynthPreviewAudio : public QIODevice
{
public:
    SynthPreviewAudio(uintptr_t handle, const QAudioFormat &format, qsizetype bufferBytes)
        : m_handle(handle), m_frameBytes(format.bytesPerFrame()), m_bufferBytes(bufferBytes),
          m_signed16(format.sampleFormat() == QAudioFormat::Int16) { open(ReadOnly | Unbuffered); }
    bool isSequential() const override { return true; }
    qint64 bytesAvailable() const override { return m_bufferBytes + QIODevice::bytesAvailable(); }

protected:
    qint64 readData(char *data, qint64 length) override
    {
        const int frames = int(std::min(length, qint64(m_bufferBytes)) / m_frameBytes);
        msxReadMIDIPreview(m_handle, data, frames, m_signed16);
        return qint64(frames) * m_frameBytes;
    }
    qint64 writeData(const char *, qint64) override { return -1; }

private:
    const uintptr_t m_handle;
    const int m_frameBytes;
    const qsizetype m_bufferBytes;
    const bool m_signed16;
};

class SynthPreviewOutput
{
public:
    QString select(uintptr_t handle, int font, int bank, int program,
                   char *(*selectPreset)(uintptr_t, int, int, int, int))
    {
        const auto device = QMediaDevices::defaultAudioOutput();
        const auto format = stereoFormat(device);
        if (!format.isValid())
            return QCoreApplication::translate("Machine", "Audio output unavailable.");
        if (device != m_device || format != m_format)
            stop(handle);
        m_device = device;
        m_format = format;
        std::unique_ptr<char, decltype(&std::free)> error(
            selectPreset(handle, format.sampleRate(), font, bank, program), &std::free);
        return error ? QString::fromUtf8(error.get()) : QString{};
    }

    bool note(uintptr_t handle, int note, int velocity)
    {
        if (!m_format.isValid() || !msxMIDIPreviewNote(handle, note, velocity))
            return false;
        if (velocity != 0 && !m_sink) {
            const qsizetype bufferBytes = qsizetype(m_format.sampleRate()) * m_format.bytesPerFrame() * 24 / 1000;
            m_pcm = std::make_unique<SynthPreviewAudio>(handle, m_format, bufferBytes);
            m_sink = std::make_unique<QAudioSink>(m_device, m_format);
            m_sink->setBufferSize(bufferBytes);
            m_sink->setVolume(0.75f);
            m_sink->start(m_pcm.get());
            if (m_sink->state() == QAudio::StoppedState) {
                stop(handle);
                return false;
            }
        }
        return true;
    }

    void stop(uintptr_t handle)
    {
        if (m_sink)
            m_sink->stop();
        m_sink.reset();
        m_pcm.reset();
        if (handle)
            msxStopMIDIPreview(handle);
    }

    static int pianoKey(int scan)
    {
#ifdef Q_OS_LINUX
        return msxMIDIPianoKey(scan);
#else
        Q_UNUSED(scan)
        return -1;
#endif
    }

private:
    QAudioDevice m_device;
    QAudioFormat m_format;
    std::unique_ptr<SynthPreviewAudio> m_pcm;
    std::unique_ptr<QAudioSink> m_sink;
};

static QVariantMap map(char *payload)
{
    std::unique_ptr<char, decltype(&std::free)> response(payload, &std::free);
    return response ? QJsonDocument::fromJson(response.get()).toVariant().toMap() : QVariantMap{};
}

class Machine;

class Desktop : public QObject
{
    Q_OBJECT
    Q_PROPERTY(QString notice READ notice NOTIFY noticeChanged)
    Q_PROPERTY(bool gamepadsSupported READ gamepadsSupported CONSTANT)
    Q_PROPERTY(QVariantList controllers READ controllers NOTIFY controllersChanged)
    Q_PROPERTY(quint64 inputTestRevision READ inputTestRevision NOTIFY inputTestChanged)

public:
    Desktop(uintptr_t handle, QQmlApplicationEngine &engine)
        : m_desktop(handle), m_engine(engine),
          m_gamepads([this] { emit controllersChanged(); }, [this] {
              ++m_inputTestRevision;
              emit inputTestChanged();
          })
    {
    }

    ~Desktop() override;

    uintptr_t handle() const { return m_desktop; }
    QString notice() const { return m_notice; }

    Q_INVOKABLE Machine *startSession(const QString &id, bool cli);
    Q_INVOKABLE void releaseSession(Machine *machine);
    Q_INVOKABLE QVariantMap desktop(const QString &action, const QString &first,
                                    const QString &second, const QString &third);

    Q_INVOKABLE void startDraftMIDIPresets() { msxStartDraftMIDIPresets(m_desktop); }
    Q_INVOKABLE void stopDraftMIDIPresets()
    {
        stopMIDIPreview();
        msxStopDraftMIDIPresets(m_desktop);
    }
    Q_INVOKABLE QVariantMap midiPresets(const QString &filter, int font) const
    {
        auto query = filter.toUtf8();
        return map(msxDraftMIDIPresets(m_desktop, query.data(), font));
    }
    Q_INVOKABLE QString selectMIDIPreview(int font, int bank, int program)
    {
        return m_synthPreview.select(m_desktop, font, bank, program, msxSelectDraftMIDIPreview);
    }
    Q_INVOKABLE QVariantMap midiPreviewStatus() const { return map(msxMIDIPreviewStatus(m_desktop)); }
    Q_INVOKABLE bool midiPreviewNote(int note, int velocity) { return m_synthPreview.note(m_desktop, note, velocity); }
    Q_INVOKABLE int midiPianoKey(int scan) const { return SynthPreviewOutput::pianoKey(scan); }
    Q_INVOKABLE void releaseMIDIPreview() { msxReleaseMIDIPreview(m_desktop); }
    Q_INVOKABLE void stopMIDIPreview() { m_synthPreview.stop(m_desktop); }

    Q_INVOKABLE QSize availableWindowSize(QWindow *window) const
    {
        const auto *screen = window && window->screen() ? window->screen() : QGuiApplication::primaryScreen();
        return screen ? screen->availableSize() : QSize(1024, 768);
    }

    Q_INVOKABLE QSize windowSize(const QString &id) const
    {
        return id.isEmpty() ? QSize() : QSettings().value(windowSizeKey(id)).toSize();
    }

    Q_INVOKABLE void saveWindowSize(const QString &id, const QSize &size)
    {
        if (!id.isEmpty() && !size.isEmpty())
            QSettings().setValue(windowSizeKey(id), size);
    }

    Q_INVOKABLE QString localPath(const QUrl &url) const { return url.toLocalFile(); }
    Q_INVOKABLE QUrl folderUrl(const QString &path) const { return QUrl::fromLocalFile(path); }
    Q_INVOKABLE QVariantList timeZoneRegions() const
    {
        QMap<QString, QStringList> regions;
        for (const auto &id : QTimeZone::availableTimeZoneIds()) {
            const auto slash = id.indexOf('/');
            if (slash > 0)
                regions[QString::fromUtf8(id.left(slash))].append(QString::fromUtf8(id));
        }
        QVariantList result;
        for (auto region = regions.begin(); region != regions.end(); ++region) {
            region.value().sort();
            result.append(QVariantMap{{"Region", region.key()}, {"Zones", region.value()}});
        }
        return result;
    }

    bool gamepadsSupported() const { return m_gamepads.supported(); }
    QVariantList controllers() const { return m_gamepads.controllers(); }
    quint64 inputTestRevision() const { return m_inputTestRevision; }

    Q_INVOKABLE QVariantMap testInputPort(const QString &first, const QString &second, int port) const
    {
        return port >= 0 && port < 2 ? m_gamepads.test({first, second}, unsigned(port)) : QVariantMap{};
    }

    Q_INVOKABLE void setInputPortTesting(bool active) { m_gamepads.setTesting(active); }

    static QString interfaceLanguage(const QString &selection)
    {
        QString language = selection;
        if (selection.isEmpty() || selection == "system") {
            const QStringList supported{"be", "de", "en", "fr", "it", "ru", "uk"};
            language = "en";
            for (const auto &candidate : QLocale::system().uiLanguages()) {
                const auto code = candidate.section('-', 0, 0);
                if (supported.contains(code)) {
                    language = code;
                    break;
                }
            }
        }
        return language;
    }

    void loadLanguage(const QString &selection)
    {
        const auto language = interfaceLanguage(selection);
        auto code = language.toUtf8();
        msxSetDesktopLocale(m_desktop, code.data());
        QCoreApplication::removeTranslator(&m_translator);
        QCoreApplication::removeTranslator(&m_qtTranslator);
        QCoreApplication::removeTranslator(&m_qmlTranslator);
        if (language != "en") {
            if (m_qtTranslator.load(QLocale(language), "qtbase", "_",
                                    QLibraryInfo::path(QLibraryInfo::TranslationsPath)))
                QCoreApplication::installTranslator(&m_qtTranslator);
            if (m_qmlTranslator.load(QLocale(language), "qtdeclarative", "_",
                                     QLibraryInfo::path(QLibraryInfo::TranslationsPath)))
                QCoreApplication::installTranslator(&m_qmlTranslator);
            if (m_translator.load(":/i18n/vsxnova_" + language + ".qm"))
                QCoreApplication::installTranslator(&m_translator);
        }
        m_engine.setUiLanguage(language);
        m_engine.retranslate();
    }

    Q_INVOKABLE QVariantMap stageSettingsLanguage(const QString &selection)
    {
        return desktop("settings-draft-language", selection, interfaceLanguage(selection), {});
    }

    Q_INVOKABLE QVariantMap applySettings(const QString &machines, const QString &roms)
    {
        const auto result = desktop("settings-draft-save", machines, roms, {});
        if (!result.contains("Error"))
            loadLanguage(result.value("Language").toString());
        return result;
    }

    QImage preview(quint64 id) const;
    void focusGamepad(uintptr_t handle, const GamepadInput::Ports &ports, bool focused)
    {
        if (focused && handle != m_focusedGuest) {
            m_gamepads.setGuest(handle, ports);
            m_focusedGuest = handle;
            m_gamepads.setFocused(true);
        } else if (focused) {
            m_gamepads.setPorts(ports);
        } else if (handle == m_focusedGuest) {
            m_gamepads.setGuest(0);
            m_focusedGuest = 0;
        }
    }

signals:
    void noticeChanged();
    void controllersChanged();
    void inputTestChanged();

private:
    static QString windowSizeKey(const QString &id)
    {
        return QStringLiteral("MachineWindows/") + QString::fromLatin1(QUrl::toPercentEncoding(id));
    }

    void setNotice(const QString &notice)
    {
        if (notice != m_notice) {
            m_notice = notice;
            emit noticeChanged();
        }
    }

    const uintptr_t m_desktop;
    QQmlApplicationEngine &m_engine;
    SynthPreviewOutput m_synthPreview;
    QTranslator m_translator, m_qtTranslator, m_qmlTranslator;
    quint64 m_inputTestRevision = 0;
    GamepadInput m_gamepads;
    uintptr_t m_focusedGuest = 0;
    quint64 m_previewID = 0;
    QString m_notice;
};

class Machine : public QObject
{
    Q_OBJECT
    Q_PROPERTY(bool running READ running NOTIFY sessionChanged)
    Q_PROPERTY(bool paused READ paused NOTIFY pausedChanged)
    Q_PROPERTY(bool recording READ recording NOTIFY recordingChanged)
    Q_PROPERTY(bool wavRecordingAvailable READ wavRecordingAvailable CONSTANT)
    Q_PROPERTY(bool audioOutput READ audioOutput NOTIFY audioOutputChanged)
    Q_PROPERTY(QString title READ title NOTIFY sessionChanged)
    Q_PROPERTY(QString profile READ profile NOTIFY sessionChanged)
    Q_PROPERTY(QUrl previewUrl READ previewUrl NOTIFY previewChanged)
    Q_PROPERTY(QString notice READ notice NOTIFY noticeChanged)
    Q_PROPERTY(QVariantMap classroomLink READ classroomLink NOTIFY classroomLinkChanged)
    Q_PROPERTY(QVariantMap keyboardStatus READ keyboardStatus NOTIFY keyboardStatusChanged)
    Q_PROPERTY(QVariantMap midiMix READ midiMix NOTIFY midiMixChanged)
    Q_PROPERTY(QVariantList midiInterpolationModes READ midiInterpolationModes CONSTANT)
    Q_PROPERTY(bool mouseAvailable READ mouseAvailable NOTIFY sessionChanged)
    Q_PROPERTY(int mousePort READ mousePort NOTIFY mousePortChanged)
    Q_PROPERTY(bool v9990Available READ v9990Available NOTIFY sessionChanged)
    Q_PROPERTY(bool v9990Selected READ v9990Selected NOTIFY videoSourceChanged)
    Q_PROPERTY(bool v9990SquarePixels READ v9990SquarePixels NOTIFY v9990SquarePixelsChanged)
    Q_PROPERTY(bool videoAutomatic READ videoAutomatic NOTIFY videoAutomaticChanged)

public:
    Machine(Desktop &desktop, quint64 previewID)
        : QObject(&desktop), m_desktop(desktop), m_previewID(previewID)
    {
        m_wavDialog.setOption(QFileDialog::DontConfirmOverwrite);
        m_wavDialog.setAcceptMode(QFileDialog::AcceptSave);
        m_wavDialog.setDefaultSuffix(QStringLiteral("wav"));
        connect(&m_wavDialog, &QFileDialog::fileSelected, this, [this](const QString &file) {
            if (!running() || !audioOutput() || recording())
                return;
            auto path = QFile::encodeName(file);
            const auto error = wavNotice(msxStartRecording(m_handle, path.data()));
            setNotice(error);
            if (error.isEmpty())
                setRecording(true);
        });
        m_classroomTimer.setInterval(500);
        connect(&m_classroomTimer, &QTimer::timeout, this, &Machine::refreshClassroomLink);
    }

    ~Machine() override
    {
        closeSession();
    }

    bool running() const { return m_handle != 0; }
    bool paused() const { return m_paused; }
    bool recording() const { return m_recording; }
    bool wavRecordingAvailable() const { return msxWAVRecordingAvailable() != 0; }
    bool audioOutput() const { return m_audioOutput; }
    QString title() const { return m_title; }
    QString profile() const { return m_profile; }
    QString notice() const { return m_notice; }
    QVariantMap classroomLink() const { return m_classroomLink; }
    QVariantMap keyboardStatus() const
    {
        return {{"ready", bool(m_keyboardIndicators & MSX_KEYBOARD_READY)},
                {"layout", m_keyboardLayout},
                {"caps", bool(m_keyboardIndicators & MSX_KEYBOARD_CAPS)},
                {"alternate", bool(m_keyboardIndicators & MSX_KEYBOARD_ALTERNATE)},
                {"mode", m_keyboardIndicators & MSX_KEYBOARD_KANA ? QStringLiteral("KANA")
                              : m_keyboardIndicators & MSX_KEYBOARD_RUS ? QStringLiteral("RUS") : QStringLiteral("CODE")}};
    }
    void setKeyboardIndicators(unsigned indicators)
    {
        if (m_keyboardIndicators != indicators) {
            m_keyboardIndicators = indicators;
            emit keyboardStatusChanged();
        }
    }
    uintptr_t handle() const { return m_handle; }
    quint64 previewID() const { return m_previewID; }
    int mousePort() const { return m_mousePort; }
    bool v9990Available() const { return m_v9990Available; }
    bool v9990Selected() const { return m_v9990Selected; }
    bool v9990SquarePixels() const { return m_v9990SquarePixels; }
    bool videoAutomatic() const { return m_videoAutomatic; }
    bool mouseAvailable() const
    {
        return running() && std::any_of(m_ports.begin(), m_ports.end(), [](const auto &port) {
            return port == "auto" || port == "mouse";
        });
    }

    Q_INVOKABLE void selectVideoSource(bool v9990)
    {
        if (running() && v9990Available())
            msxSelectVideoSource(m_handle, v9990);
    }

    Q_INVOKABLE void setVideoAutomatic(bool automatic)
    {
        if (running() && v9990Available() && automatic != m_videoAutomatic &&
            msxSetVideoAutomatic(m_handle, automatic)) {
            m_videoAutomatic = automatic;
            emit videoAutomaticChanged();
        }
    }

    Q_INVOKABLE void setV9990SquarePixels(bool enabled, bool persist)
    {
        if (!running() || !v9990Available() || enabled == v9990SquarePixels())
            return;
        const std::unique_ptr<char, decltype(&std::free)> failure(
            msxSetV9990SquarePixels(m_handle, enabled, persist), &std::free);
        if (failure) {
            setNotice(QString::fromUtf8(failure.get()));
            return;
        }
        updateV9990SquarePixels(enabled);
    }

    void setDisplayedVideoSource(bool v9990)
    {
        if (std::exchange(m_v9990Selected, v9990) != v9990)
            emit videoSourceChanged();
    }

    Q_INVOKABLE bool toggleMouse()
    {
        if (!running())
            return false;
        const int next = m_mousePort < 0 ? availableMousePort() : -1;
        if (m_mousePort < 0 && next < 0) {
            setNotice(tr("There is no free automatic port for the MSX mouse."));
            return false;
        }
        if (!msxSetMousePort(m_handle, next)) {
            setNotice(tr("Could not change the MSX mouse connection."));
            return false;
        }
        if (m_mouseOnAuto)
            m_ports[m_mousePort] = QStringLiteral("auto");
        m_mousePort = next;
        m_mouseOnAuto = next >= 0 && m_ports[next] == "auto";
        if (m_mouseOnAuto)
            m_ports[next] = QStringLiteral("mouse");
        m_desktop.focusGamepad(m_handle, m_ports, m_inputFocused && !m_paused);
        emit mousePortChanged();
        return true;
    }

    void setInputFocus(bool focused)
    {
        if (!running() || m_inputFocused == focused)
            return;
        m_inputFocused = focused;
        msxFocus(m_handle, focused);
        m_desktop.focusGamepad(m_handle, m_ports, focused && !m_paused);
    }

    const QImage &preview() const { return m_preview; }
    QUrl previewUrl() const
    {
        if (m_preview.isNull())
            return {};
        return QUrl(QStringLiteral("image://machine-preview/%1/%2").arg(m_previewID).arg(m_previewRevision));
    }

    void storePreview(QImage frame)
    {
        m_preview = std::move(frame);
        ++m_previewRevision;
        emit previewChanged();
    }

    Q_INVOKABLE QVariantMap media(const QString &action, const QString &kind, int drive,
                                  const QUrl &source, bool writable, quint32 partition, bool remember)
    {
        if (!running())
            return {};
        auto command = action.toUtf8(), device = kind.toUtf8(), path = source.toLocalFile().toUtf8();
        auto response = map(msxMedia(m_handle, command.data(), device.data(), drive, path.data(), writable, partition, remember));
        if (response.value(QStringLiteral("Restarted")).toBool())
            finishReset(response.value(QStringLiteral("Paused")).toBool());
        return response;
    }

    Q_INVOKABLE QString localPath(const QUrl &url) const { return url.toLocalFile(); }
    Q_INVOKABLE QUrl folderUrl(const QString &path) const { return QUrl::fromLocalFile(path); }
    Q_INVOKABLE QUrl containingFolderUrl(const QString &path) const
    {
        return QUrl::fromLocalFile(QFileInfo(path).absolutePath());
    }

    QVariantMap midiMix() const
    {
        MSXMIDIMix mix{};
        const int status = running() ? msxMIDIMix(m_handle, &mix, 0) : MSX_MIDI_INACTIVE;
        const QVariantMap reverbParameters{
            {"reverb-room-size", mix.room_size}, {"reverb-damp", mix.damping},
            {"reverb-width", mix.width}, {"reverb-level", mix.level}};
        const QVariantMap chorusParameters{
            {"chorus-depth", mix.chorus_depth}, {"chorus-speed", mix.chorus_speed},
            {"chorus-level", mix.chorus_level}, {"chorus-voices", mix.chorus_voices},
            {"chorus-waveform", mix.chorus_triangle ? QStringLiteral("triangle") : QStringLiteral("sine")}};
        return {{"available", status == MSX_MIDI_ACTIVE || status == MSX_MIDI_MUNT},
                {"fluidSynth", status == MSX_MIDI_ACTIVE}, {"munt", status == MSX_MIDI_MUNT},
                {"romDescription", QString::fromUtf8(mix.rom_description)},
                {"supportedModel", status != MSX_MIDI_INACTIVE},
                {"unsupported", status == MSX_MIDI_UNSUPPORTED}, {"gainDB", mix.gain_db}, {"muted", mix.muted != 0},
                {"reverb", mix.reverb != 0}, {"chorus", mix.chorus != 0},
                {"reverbParameters", reverbParameters}, {"chorusParameters", chorusParameters},
                {"polyphony", mix.polyphony}, {"interpolation", mix.interpolation},
                {"bankSelect", QString::fromLatin1(mix.bank_select).toUpper()},
                {"appliedBankSelect", QString::fromLatin1(mix.applied_bank_select).toUpper()},
                {"pending", mix.pending != 0}, {"synthError", mix.synth_error != 0}};
    }

    QVariantList midiInterpolationModes() const
    {
        return map(msxMIDIInterpolationModes()).value("Modes").toList();
    }

    Q_INVOKABLE QVariantMap midiDiagnostics() const
    {
        return running() ? map(msxMIDIDiagnostics(m_handle)).value("Diagnostics").toMap() : QVariantMap{};
    }

    Q_INVOKABLE QVariantMap midiSoundFonts() const
    {
        return running() ? map(msxMIDISoundFonts(m_handle, nullptr)) : QVariantMap{};
    }

    Q_INVOKABLE QVariantMap midiPresets(const QString &filter, int font) const
    {
        if (!running())
            return {};
        auto query = filter.toUtf8();
        return map(msxMIDIPresets(m_handle, query.data(), font));
    }

    Q_INVOKABLE QString selectMIDIPreview(int font, int bank, int program)
    {
        return running() ? m_synthPreview.select(m_handle, font, bank, program, msxSelectMIDIPreview)
                         : tr("The machine has stopped.");
    }

    Q_INVOKABLE QVariantMap midiPreviewStatus() const
    {
        return running() ? map(msxMIDIPreviewStatus(m_handle)) : QVariantMap{};
    }

    Q_INVOKABLE bool midiPreviewNote(int note, int velocity)
    {
        return running() && m_synthPreview.note(m_handle, note, velocity);
    }

    Q_INVOKABLE bool midiKeyboardNote(int channel, int note, int velocity)
    {
        return running() && msxMIDIKeyboardNote(m_handle, channel, note, velocity);
    }

    Q_INVOKABLE int midiPianoKey(int scan) const { return SynthPreviewOutput::pianoKey(scan); }

    Q_INVOKABLE void releaseMIDIKeyboard()
    {
        if (running())
            msxReleaseMIDIKeyboard(m_handle);
    }

    Q_INVOKABLE void stopMIDIPreview() { m_synthPreview.stop(m_handle); }

    Q_INVOKABLE QVariantMap applyMIDISoundFonts(const QVariantList &fonts)
    {
        if (!running())
            return {};
        auto changes = QJsonDocument::fromVariant(fonts).toJson(QJsonDocument::Compact);
        return map(msxMIDISoundFonts(m_handle, changes.data()));
    }

    Q_INVOKABLE QUrl soundFontFolder(const QString &path) const
    {
        return QUrl::fromLocalFile(path.isEmpty() ? QDir::homePath() : QFileInfo(path).absolutePath());
    }

    Q_INVOKABLE void setMIDIMetering(bool enabled)
    {
        if (running())
            msxSetMIDIMetering(m_handle, enabled);
    }

    Q_INVOKABLE bool silenceMIDI()
    {
        return running() && command("midi-silence");
    }

    Q_INVOKABLE void setMIDIMix(const QVariantMap &settings)
    {
        const auto reverb = settings.value("reverbParameters").toMap();
        const auto chorus = settings.value("chorusParameters").toMap();
        MSXMIDIMix mix{};
        mix.gain_db = settings.value("gainDB").toDouble();
        mix.muted = settings.value("muted").toBool();
        mix.reverb = settings.value("reverb").toBool();
        mix.chorus = settings.value("chorus").toBool();
        mix.room_size = reverb.value("reverb-room-size").toDouble();
        mix.damping = reverb.value("reverb-damp").toDouble();
        mix.width = reverb.value("reverb-width").toDouble();
        mix.level = reverb.value("reverb-level").toDouble();
        mix.chorus_depth = chorus.value("chorus-depth").toDouble();
        mix.chorus_speed = chorus.value("chorus-speed").toDouble();
        mix.chorus_level = chorus.value("chorus-level").toDouble();
        mix.chorus_voices = chorus.value("chorus-voices").toInt();
        mix.chorus_triangle = chorus.value("chorus-waveform").toString() == QStringLiteral("triangle");
        mix.polyphony = settings.value("polyphony").toInt();
        mix.interpolation = settings.value("interpolation").toInt();
        const auto bankSelect = settings.value("bankSelect").toString().toLatin1();
        if (bankSelect.size() < qsizetype(sizeof(mix.bank_select)))
            std::copy(bankSelect.begin(), bankSelect.end(), mix.bank_select);
        const int status = running() ? msxMIDIMix(m_handle, &mix, 1) : MSX_MIDI_INACTIVE;
        if (status == MSX_MIDI_ACTIVE || status == MSX_MIDI_MUNT) {
            m_midiMixPending = true;
            emit midiMixChanged();
        }
    }

    bool start(const QString &id, bool cli)
    {
        const auto machine = cli ? QVariantMap{} : m_desktop.desktop("profile", id, {}, {});
        if (machine.contains("Error")) {
            setNotice(machine.value("Error").toString());
            return false;
        }
        auto profile = id.toUtf8();
        const auto device = QMediaDevices::defaultAudioOutput();
        const auto format = stereoFormat(device);
        int rate = format.isValid() ? format.sampleRate() : 0;
        int sinkFrames = 0;
        char *failure = nullptr;
        m_handle = msxStart(m_desktop.handle(), profile.data(), cli, &rate, &sinkFrames, &failure);
        if (!m_handle) {
            setNotice(failure ? QString::fromUtf8(failure) : tr("Could not start the machine."));
            std::free(failure);
            return false;
        }
        m_title = cli ? QStringLiteral("VSXNova") : machine.value("Profile").toMap().value("Name").toString();
        m_profile = id;
        std::unique_ptr<char, decltype(&std::free)> layout(msxKeyboardLayoutName(m_handle), &std::free);
        m_keyboardLayout = layout ? QString::fromUtf8(layout.get()) : QString{};
        const auto ports = map(msxInputPorts(m_handle)).value("Ports").toList();
        m_ports = {ports.value(0).toString(), ports.value(1).toString()};
        m_mousePort = msxMousePort(m_handle);
        m_mouseOnAuto = false;
        m_v9990Available = msxHasV9990(m_handle);
        updateV9990SquarePixels(msxV9990SquarePixels(m_handle) != 0);
        if (rate != 0)
            startPlayback(device, format, sinkFrames);
        setNotice({});
        refreshClassroomLink();
        if (!m_classroomLink.isEmpty())
            m_classroomTimer.start();
        emit sessionChanged();
        emit midiMixChanged();
        emit mousePortChanged();
        return true;
    }

    Q_INVOKABLE void stop()
    {
        setNotice(closeSession());
    }

    Q_INVOKABLE void toggleRecording(QWindow *window)
    {
        if (!wavRecordingAvailable() || !running())
            return;
        if (recording()) {
            setNotice(wavNotice(msxStopRecording(m_handle)));
            setRecording(false);
            return;
        }
        if (!audioOutput())
            return;
        m_wavDialog.setWindowTitle(tr("Save WAV recording"));
        m_wavDialog.setNameFilter(tr("WAV audio (*.wav)"));
        m_wavDialog.winId();
        m_wavDialog.windowHandle()->setTransientParent(window);
        m_wavDialog.open();
    }

    Q_INVOKABLE bool setPaused(bool paused)
    {
        if (!running() || paused == m_paused)
            return running();
        if (!command(paused ? "pause" : "resume"))
            return false;
        m_paused = paused;
        resetPlayback(!paused);
        m_desktop.focusGamepad(m_handle, m_ports, m_inputFocused && !paused);
        emit pausedChanged();
        return true;
    }

    Q_INVOKABLE void reset(bool toBasic = false)
    {
        if (!running() || !command(toBasic ? "reset-basic" : "reset"))
            return;
        finishReset();
    }

    void finishReset(bool paused = false)
    {
        resetPlayback(!paused);
        if (std::exchange(m_paused, paused) != paused) {
            m_desktop.focusGamepad(m_handle, m_ports, m_inputFocused && !paused);
            emit pausedChanged();
        }
    }

    void poll()
    {
        if (!running())
            return;
        MSXMIDIMix mix{};
        msxMIDIMix(m_handle, &mix, 0);
        const bool bankChanged = m_appliedMIDIBankSelect != mix.applied_bank_select;
        if (bankChanged)
            m_appliedMIDIBankSelect = mix.applied_bank_select;
        const bool mixSettled = m_midiMixPending && !mix.pending;
        if (mixSettled)
            m_midiMixPending = false;
        if (bankChanged || mixSettled)
            emit midiMixChanged();
        const int result = msxDone(m_handle);
        if (result) {
            std::unique_ptr<char, decltype(&std::free)> error(msxGuestError(m_handle), &std::free);
            auto notice = closeSession();
            if (result == 2) {
                if (!notice.isEmpty())
                    notice.prepend('\n');
                notice.prepend(error ? QString::fromUtf8(error.get()) : tr("The machine stopped with an error."));
            }
            if (!notice.isEmpty())
                setNotice(notice);
        } else if (recording()) {
            const auto notice = wavNotice(msxRecordingError(m_handle));
            if (!notice.isEmpty()) {
                setRecording(false);
                setNotice(notice);
            }
        }
    }

signals:
    void sessionChanged();
    void mousePortChanged();
    void videoSourceChanged();
    void v9990SquarePixelsChanged();
    void videoAutomaticChanged();
    void pausedChanged();
    void recordingChanged();
    void audioOutputChanged();
    void previewChanged();
    void noticeChanged();
    void noticeRaised(const QString &message);
    void classroomLinkChanged();
    void keyboardStatusChanged();
    void midiMixChanged();

private:
    static QString wavNotice(char *message)
    {
        std::unique_ptr<char, decltype(&std::free)> error(message, &std::free);
        return error ? tr("WAV recording failed: %1").arg(QString::fromUtf8(error.get())) : QString{};
    }

    bool command(QByteArray action)
    {
        const auto result = msxMachineCommand(m_handle, action.data());
        if (result == MSX_COMMAND_MEDIA_BUSY) {
            setNotice(tr("Wait for the media change to finish before resetting."));
            return false;
        }
        if (result)
            return true;
        setNotice(tr("Could not send the command to the machine."));
        return false;
    }

    void setNotice(const QString &notice)
    {
        if (notice != m_notice) {
            m_notice = notice;
            emit noticeChanged();
        }
        if (!notice.isEmpty())
            emit noticeRaised(notice);
    }

    void refreshClassroomLink()
    {
        auto link = running() ? map(msxClassroomLink(m_handle)) : QVariantMap{};
        if (link != m_classroomLink) {
            m_classroomLink = std::move(link);
            emit classroomLinkChanged();
        }
    }

    void setRecording(bool recording)
    {
        if (m_recording != recording) {
            m_recording = recording;
            emit recordingChanged();
        }
    }

    void setAudioOutput(bool available)
    {
        if (std::exchange(m_audioOutput, available) != available)
            emit audioOutputChanged();
    }

    void startPlayback(const QAudioDevice &device, const QAudioFormat &format, int sinkFrames)
    {
        m_playback = new GuestPlayback(m_handle, device, format, sinkFrames);
        m_playback->moveToThread(&m_audioThread);
        connect(&m_audioThread, &QThread::finished, m_playback, &QObject::deleteLater);
        connect(m_playback, &GuestPlayback::availabilityChanged, this, [this](quint64 revision, bool available) {
            if (revision == m_audioRevision)
                setAudioOutput(available);
        });
        connect(m_playback, &GuestPlayback::failed, this, [this](quint64 revision) {
            if (revision == m_audioRevision)
                disableUnavailableAudio();
        });
        m_audioThread.start();
        resetPlayback(true);
    }

    void resetPlayback(bool playing)
    {
        if (m_playback) {
            const auto revision = ++m_audioRevision;
            QMetaObject::invokeMethod(m_playback, [playback = m_playback, revision, playing] {
                playback->reset(revision, playing);
            }, Qt::QueuedConnection);
        }
        setAudioOutput(false);
    }

    void stopPlayback()
    {
        if (m_playback) {
            ++m_audioRevision;
            m_audioThread.quit();
            // The stream must release its Go handle before the session closes.
            m_audioThread.wait();
            m_playback = nullptr;
        }
        setAudioOutput(false);
    }

    void disableUnavailableAudio()
    {
        stopPlayback();
        m_wavDialog.reject();
        std::unique_ptr<char, decltype(&std::free)> error(msxDisableAudio(m_handle), &std::free);
        setRecording(false);
        emit midiMixChanged();
        setNotice(error ? QString::fromUtf8(error.get()) : tr("Audio output unavailable."));
    }

    int availableMousePort() const
    {
        for (int port : {0, 1}) {
            if (m_ports[port] == "mouse")
                return port;
        }
        // Leave the numeric keypad on automatic port 1 when possible.
        for (int port : {1, 0}) {
            if (m_ports[port] == "auto" &&
                m_desktop.testInputPort(m_ports[0], m_ports[1], port).value("Mode") != "gamepad")
                return port;
        }
        return -1;
    }

    QString closeSession()
    {
        if (!running())
            return {};
        if (m_wavDialog.isVisible())
            m_wavDialog.reject();
        stopMIDIPreview();
        m_classroomTimer.stop();
        stopPlayback();
        m_desktop.focusGamepad(m_handle, m_ports, false);
        m_inputFocused = false;
        m_midiMixPending = false;
        m_appliedMIDIBankSelect.clear();
        char *mediaError = nullptr;
        auto notice = wavNotice(msxClose(std::exchange(m_handle, 0), &mediaError));
        const std::unique_ptr<char, decltype(&std::free)> mediaNotice(mediaError, &std::free);
        if (mediaNotice) {
            if (!notice.isEmpty())
                notice += u'\n';
            notice += tr("Could not finish changing media: %1").arg(QString::fromUtf8(mediaNotice.get()));
        }
        refreshClassroomLink();
        m_title.clear();
        m_profile.clear();
        m_keyboardLayout.clear();
        setKeyboardIndicators(0);
        m_mousePort = -1;
        m_mouseOnAuto = false;
        m_v9990Available = false;
        setDisplayedVideoSource(false);
        updateV9990SquarePixels(false);
        if (!std::exchange(m_videoAutomatic, true))
            emit videoAutomaticChanged();
        storePreview({});
        if (std::exchange(m_paused, false))
            emit pausedChanged();
        setRecording(false);
        emit sessionChanged();
        emit midiMixChanged();
        emit mousePortChanged();
        return notice;
    }

    void updateV9990SquarePixels(bool enabled)
    {
        if (std::exchange(m_v9990SquarePixels, enabled) != enabled)
            emit v9990SquarePixelsChanged();
    }

    Desktop &m_desktop;
    const quint64 m_previewID;
    QFileDialog m_wavDialog;
    QThread m_audioThread;
    GuestPlayback *m_playback = nullptr;
    quint64 m_audioRevision = 0;
    SynthPreviewOutput m_synthPreview;
    QTimer m_classroomTimer;
    bool m_audioOutput = false;
    GamepadInput::Ports m_ports{};
    int m_mousePort = -1;
    bool m_mouseOnAuto = false;
    bool m_v9990Available = false, m_v9990Selected = false, m_videoAutomatic = true;
    bool m_v9990SquarePixels = false;
    uintptr_t m_handle = 0;
    QString m_title, m_profile, m_notice;
    QVariantMap m_classroomLink;
    QString m_keyboardLayout;
    unsigned m_keyboardIndicators = 0;
    QImage m_preview;
    quint64 m_previewRevision = 0;
    bool m_paused = false;
    bool m_recording = false;
    bool m_inputFocused = false;
    bool m_midiMixPending = false;
    QByteArray m_appliedMIDIBankSelect;
};

Desktop::~Desktop()
{
    stopDraftMIDIPresets();
    for (auto *machine : findChildren<Machine *>(Qt::FindDirectChildrenOnly))
        delete machine;
    QCoreApplication::removeTranslator(&m_translator);
    QCoreApplication::removeTranslator(&m_qtTranslator);
    QCoreApplication::removeTranslator(&m_qmlTranslator);
    msxCloseDesktop(m_desktop);
}

Machine *Desktop::startSession(const QString &id, bool cli)
{
    auto machine = std::make_unique<Machine>(*this, ++m_previewID);
    if (!machine->start(id, cli)) {
        setNotice(machine->notice());
        return nullptr;
    }
    setNotice({});
    QQmlEngine::setObjectOwnership(machine.get(), QQmlEngine::CppOwnership);
    return machine.release();
}

void Desktop::releaseSession(Machine *machine)
{
    if (machine)
        machine->deleteLater();
}

QImage Desktop::preview(quint64 id) const
{
    for (auto *machine : findChildren<Machine *>(Qt::FindDirectChildrenOnly)) {
        if (machine->previewID() == id)
            return machine->preview();
    }
    return {};
}

QVariantMap Desktop::desktop(const QString &action, const QString &first,
                             const QString &second, const QString &third)
{
    if (action == "remove") {
        for (auto *machine : findChildren<Machine *>(Qt::FindDirectChildrenOnly)) {
            if (machine->running() && machine->profile() == first)
                return {{"Error", Machine::tr("Switch off the running machine first.")}};
        }
    }
    if (action == "open-machine-folder" || action == "remove" || action == "machine-draft-trash") {
        const bool draft = action == "machine-draft-trash";
        const auto result = desktop(draft ? "machine-draft-trash-folder" : "machine-folder", first, {}, {});
        if (result.contains("Error"))
            return result;
        const auto path = result.value("Path").toString();
        if (action == "open-machine-folder") {
            if (!QDesktopServices::openUrl(QUrl::fromLocalFile(path)))
                return {{"Error", Machine::tr("Could not open the machine folder.")}};
        } else {
#ifdef Q_OS_LINUX
            // With a custom machines directory, the XDG data directory may not exist yet.
            if (!QDir().mkpath(QStandardPaths::writableLocation(QStandardPaths::GenericDataLocation)))
                return {{"Error", Machine::tr("Could not create the data directory for the Trash.")}};
#endif
            QFile directory(path);
            if (!directory.moveToTrash())
                return {{"Error", directory.errorString()}};
            if (draft)
                return desktop("machine-draft-cancel", "keep", {}, {});
        }
        return {};
    }
    auto command = action.toUtf8();
    auto a = first.toUtf8(), b = second.toUtf8(), c = third.toUtf8();
    return map(msxDesktop(m_desktop, command.data(), a.data(), b.data(), c.data()));
}

class MachinePreview : public QQuickImageProvider
{
public:
    explicit MachinePreview(const Desktop &desktop) : QQuickImageProvider(Image), m_desktop(desktop) {}

    QImage requestImage(const QString &id, QSize *size, const QSize &) override
    {
        const auto preview = m_desktop.preview(id.section('/', 0, 0).toULongLong());
        if (size)
            *size = preview.size();
        return preview;
    }

private:
    const Desktop &m_desktop;
};

class ShortcutRecorder : public QQuickItem
{
    Q_OBJECT
    Q_PROPERTY(bool recording READ recording WRITE setRecording NOTIFY recordingChanged)

public:
    using QQuickItem::QQuickItem;
    bool recording() const { return m_recording; }
    void setRecording(bool recording)
    {
        if (m_recording == recording)
            return;
        m_recording = recording;
        m_modifiers = {};
        if (recording)
            forceActiveFocus(Qt::ShortcutFocusReason);
        emit recordingChanged();
    }

signals:
    void recordingChanged();
    void recorded(const QString &shortcut);

protected:
    bool event(QEvent *event) override
    {
        if (m_recording && event->type() == QEvent::ShortcutOverride) {
            event->accept();
            return true;
        }
        return QQuickItem::event(event);
    }

    void keyPressEvent(QKeyEvent *event) override
    {
        if (!m_recording) {
            event->ignore();
            return;
        }
        event->accept();
        if (event->isAutoRepeat())
            return;
        if (event->key() == Qt::Key_Escape) {
            setRecording(false);
            return;
        }
        if (const auto modifier = modifierFor(event->key()); modifier != Qt::NoModifier) {
            m_modifiers |= modifier;
            return;
        }
        std::unique_ptr<char, decltype(&std::free)> name(msxShortcutKeyName(event->nativeScanCode()), std::free);
        if (name && *name)
            emit recorded(shortcut(QString::fromUtf8(name.get())));
    }

    void keyReleaseEvent(QKeyEvent *event) override
    {
        if (!m_recording) {
            event->ignore();
            return;
        }
        event->accept();
        if (event->isAutoRepeat())
            return;
        const auto modifier = modifierFor(event->key());
        if (!m_modifiers.testFlag(modifier) || modifier == Qt::NoModifier)
            return;
        const auto combination = shortcut();
        m_modifiers &= ~modifier;
        if (combination.contains(u'+'))
            emit recorded(combination);
    }

    void focusOutEvent(QFocusEvent *event) override
    {
        setRecording(false);
        QQuickItem::focusOutEvent(event);
    }

private:
    static Qt::KeyboardModifier modifierFor(int key)
    {
        switch (key) {
        case Qt::Key_Control: return Qt::ControlModifier;
        case Qt::Key_Shift: return Qt::ShiftModifier;
        case Qt::Key_Alt:
        case Qt::Key_AltGr: return Qt::AltModifier;
        case Qt::Key_Meta: return Qt::MetaModifier;
        default: return Qt::NoModifier;
        }
    }

    QString shortcut(const QString &key = {}) const
    {
        QStringList parts;
        if (m_modifiers.testFlag(Qt::ControlModifier)) parts << QStringLiteral("Ctrl");
        if (m_modifiers.testFlag(Qt::ShiftModifier)) parts << QStringLiteral("Shift");
        if (m_modifiers.testFlag(Qt::AltModifier)) parts << QStringLiteral("Alt");
        if (m_modifiers.testFlag(Qt::MetaModifier)) parts << QStringLiteral("Meta");
        if (!key.isEmpty()) parts << key;
        return parts.join(u'+');
    }

    bool m_recording = false;
    Qt::KeyboardModifiers m_modifiers;
};

class GuestDisplay : public QQuickItem
{
    Q_OBJECT
    Q_PROPERTY(Machine *machine READ machine WRITE setMachine)
    Q_PROPERTY(QString mouseStatus READ mouseStatus NOTIFY mouseStatusChanged)
    Q_PROPERTY(bool pointerOwned READ pointerOwned NOTIFY mouseStatusChanged)
    Q_PROPERTY(QVariantMap videoStats READ videoStats NOTIFY videoStatsChanged)

public:
    explicit GuestDisplay(QQuickItem *parent = nullptr)
        : QQuickItem(parent), m_mouse(
            [this](double dx, double dy) { mouseMotion(dx, dy); },
            [this](bool active) { mouseCaptureChanged(active); })
    {
        setFlag(ItemHasContents);
        setAcceptedMouseButtons(Qt::LeftButton | Qt::RightButton);
        connect(hostLayout(), &HostLayout::alphabetChanged, this, [this](int) {
            syncInputFocus();
        });
        connect(&m_frameTimer, &QTimer::timeout, this, &GuestDisplay::newFrame);
        connect(this, &QQuickItem::visibleChanged, this, [this] {
            if (!isVisible())
                releaseMouse();
            syncInputFocus();
        });
        connect(this, &QQuickItem::windowChanged, this, [this](QQuickWindow *display) {
            disconnect(m_windowActivation);
            if (display) {
                m_windowActivation = connect(display, &QWindow::activeChanged, this, [this, display] {
                    if (!display->isActive())
                        releaseMouse();
                    syncInputFocus();
                });
            }
            resetVideoStats();
            syncInputFocus();
        });
    }

    QString mouseStatus() const
    {
        if (!m_machine || m_machine->mousePort() < 0)
            return {};
        if (pointerOwned())
            return tr("Ctrl+Alt to release the mouse");
        if (!PointerCapture::supported() || m_captureFailed)
            return tr("Mouse capture unavailable");
        return tr("Mouse released");
    }

    bool pointerOwned() const { return m_mouse.active() || m_mouse.pending(); }

    Machine *machine() const { return m_machine; }
    QVariantMap videoStats() const { return m_videoStats; }

    Q_INVOKABLE void capturePreview()
    {
        const auto &image = m_images[m_imageIndex].image;
        if (!m_machine || !m_machine->running() || image.isNull() || !m_frame.aspect_height)
            return;
        const int height = 240;
        const int width = qRound(height * m_frame.aspect_width / double(m_frame.aspect_height));
        const QSize size(width, height);
        m_machine->storePreview(image.size() == size ? image.copy()
            : image.scaled(size, Qt::IgnoreAspectRatio, Qt::SmoothTransformation));
    }

    void setMachine(Machine *machine)
    {
        if (m_machine == machine)
            return;
        releaseMouse();
        if (m_machine) {
            m_machine->setInputFocus(false);
            disconnect(m_machine, nullptr, this, nullptr);
        }
        m_machine = machine;
        if (m_machine) {
            connect(m_machine, &Machine::sessionChanged, this, &GuestDisplay::sessionChanged);
            connect(m_machine, &Machine::mousePortChanged, this, [this] {
                releaseMouse();
                m_captureFailed = false;
                emit mouseStatusChanged();
            });
            connect(m_machine, &Machine::pausedChanged, this, [this] {
                if (m_machine->paused())
                    releaseMouse();
                emit mouseStatusChanged();
            });
        }
        sessionChanged();
    }

signals:
    void mouseStatusChanged();
    void videoStatsChanged();

protected:
    void geometryChange(const QRectF &geometry, const QRectF &old) override
    {
        QQuickItem::geometryChange(geometry, old);
        update();
    }

    void keyPressEvent(QKeyEvent *event) override { keyEvent(event, true); }
    void keyReleaseEvent(QKeyEvent *event) override { keyEvent(event, false); }

    void focusInEvent(QFocusEvent *event) override
    {
        QQuickItem::focusInEvent(event);
        syncInputFocus();
    }

    void focusOutEvent(QFocusEvent *event) override
    {
        releaseMouse();
        if (m_machine)
            m_machine->setInputFocus(false);
        QQuickItem::focusOutEvent(event);
    }

    void mousePressEvent(QMouseEvent *event) override
    {
        if (!m_machine || !m_machine->running() || m_machine->paused())
            return;
        forceActiveFocus(Qt::MouseFocusReason);
        if (m_mouse.active()) {
            sendMouseButton(event->button(), true);
        } else if (m_machine->mousePort() >= 0 && !m_mouse.pending() && event->button() == Qt::LeftButton) {
            m_capturePress = true;
            m_captureFailed = !m_mouse.start(window(), mouseAnchor());
            emit mouseStatusChanged();
        }
    }

    void mouseDoubleClickEvent(QMouseEvent *event) override { mousePressEvent(event); }

    void mouseReleaseEvent(QMouseEvent *event) override
    {
        if (event->button() == Qt::LeftButton && std::exchange(m_capturePress, false))
            return;
        if (m_mouse.active())
            sendMouseButton(event->button(), false);
    }

    QSGNode *updatePaintNode(QSGNode *previous, UpdatePaintNodeData *) override
    {
        const double aspect = m_frame.aspect_height ? m_frame.aspect_width / double(m_frame.aspect_height) : 1.0;
        double w = std::min(width(), height() * aspect);
        if (m_frame.test_card && window())
            w = std::min(w, m_frame.width / window()->devicePixelRatio());
        const double h = w / aspect;
        const QRectF rect((width() - w) / 2, (height() - h) / 2, w, h);
        bool submitted = false;
        auto *node = syncGuestVideo(window(), previous, m_images[m_imageIndex].image,
                                    std::exchange(m_damage, {}), rect, submitted);
        if (submitted)
            m_presentation->submit(m_frame.update);
        return node;
    }

private:
    QPoint mouseAnchor() const { return mapToGlobal(boundingRect().center()).toPoint(); }

    void mouseMotion(double dx, double dy)
    {
        if (!m_mouse.active() || !m_machine || !m_machine->running() || m_machine->paused())
            return;
        const auto scale = window()->devicePixelRatio();
        msxMouseMotion(m_machine->handle(), dx * scale, dy * scale);
    }

    void sendMouseButton(Qt::MouseButton button, bool pressed)
    {
        // Deliver motion since the last X11 sample before the click.
        m_mouse.sample(mouseAnchor());
        if (button == Qt::LeftButton || button == Qt::RightButton)
            msxMouseButton(m_machine->handle(), button == Qt::LeftButton ? 1 : 2, pressed);
    }

    void mouseCaptureChanged(bool active)
    {
        if (active) {
            if (!m_machine || !m_machine->running() || m_machine->paused() ||
                !isVisible() || !hasActiveFocus() || !msxMouseCapture(m_machine->handle(), 1)) {
                releaseMouse();
                return;
            }
            setCursor(Qt::BlankCursor);
        } else {
            unsetCursor();
            if (m_machine && m_machine->running())
                msxMouseCapture(m_machine->handle(), 0);
        }
        emit mouseStatusChanged();
    }

    void releaseMouse()
    {
        const bool wasPending = !m_mouse.active() && m_mouse.pending();
        m_capturePress = false;
        m_mouse.stop();
        if (wasPending)
            emit mouseStatusChanged();
    }

    void keyEvent(QKeyEvent *event, bool pressed)
    {
        if (!m_machine || !m_machine->running() || event->nativeScanCode() == 0) {
            event->ignore();
            return;
        }
        const auto modifiers = event->modifiers();
        const auto key = event->key();
        if (event->isAutoRepeat()) {
            event->accept();
            return;
        }
        if (pressed && (m_mouse.active() || m_mouse.pending()) &&
            ((key == Qt::Key_Control && modifiers.testFlag(Qt::AltModifier)) ||
             (key == Qt::Key_Alt && modifiers.testFlag(Qt::ControlModifier)))) {
            m_releaseKey = event->nativeScanCode();
            releaseMouse();
        } else if (event->nativeScanCode() == m_releaseKey) {
            if (!pressed)
                m_releaseKey = 0;
        } else {
            const auto codepoints = event->text().toUcs4();
            const bool textKey = !(modifiers & (Qt::ControlModifier | Qt::AltModifier | Qt::MetaModifier))
                || modifiers.testFlag(Qt::GroupSwitchModifier);
            const auto symbol = pressed && textKey && !modifiers.testFlag(Qt::KeypadModifier)
                && codepoints.size() == 1 && QChar::isPrint(codepoints.front()) ? codepoints.front() : 0U;
            msxKey(m_machine->handle(), event->nativeScanCode(), pressed, symbol);
        }
        event->accept();
    }

    void sessionChanged()
    {
        releaseMouse();
        m_releaseKey = 0;
        m_captureFailed = false;
        emit mouseStatusChanged();
        m_images = {};
        m_damage = {};
        m_frame = {};
        m_testCardViewport = {};
        resetVideoStats();
        if (m_machine && m_machine->running()) {
            syncInputFocus();
            m_frameTimer.start(16);
        } else {
            m_frameTimer.stop();
        }
        update();
    }

    static qint64 processCpuTime()
    {
        timespec time{};
        if (clock_gettime(CLOCK_PROCESS_CPUTIME_ID, &time) != 0)
            return -1;
        return qint64(time.tv_sec) * 1000000000 + time.tv_nsec;
    }

    QString rendererName() const
    {
        if (!window())
            return {};
        switch (window()->rendererInterface()->graphicsApi()) {
        case QSGRendererInterface::Software: return tr("Software");
        case QSGRendererInterface::OpenGL: return QStringLiteral("OpenGL");
        case QSGRendererInterface::Vulkan: return QStringLiteral("Vulkan");
        case QSGRendererInterface::Metal: return QStringLiteral("Metal");
        case QSGRendererInterface::Direct3D11: return QStringLiteral("Direct3D 11");
        case QSGRendererInterface::Null: return tr("Null");
        default: return {};
        }
    }

    void resetVideoStats()
    {
        disconnect(m_windowPresentation);
        m_presentation = std::make_shared<GuestPresentation>();
        if (auto *display = window()) {
            m_windowPresentation = connect(display, &QQuickWindow::frameSwapped, this,
                [presentation = m_presentation] { presentation->present(); }, Qt::DirectConnection);
        }
        m_lastProcessCpu = processCpuTime();
        m_videoStatsTime.start();
        m_videoStats.clear();
        emit videoStatsChanged();
    }

    void sampleVideoStats()
    {
        if (m_videoStatsTime.elapsed() < 1000)
            return;
        const auto elapsed = m_videoStatsTime.nsecsElapsed();
        m_videoStatsTime.start();
        const auto cpu = processCpuTime();
        m_videoStats = {
            {"renderer", rendererName()},
            {"missed", QVariant::fromValue(m_presentation->missed())},
            {"late", QVariant::fromValue(quint64(msxLateVideoFields(m_machine->handle())))},
        };
        if (m_lastProcessCpu >= 0 && cpu >= m_lastProcessCpu)
            m_videoStats.insert("cpu", (cpu - m_lastProcessCpu) * 100.0 / elapsed);
        m_lastProcessCpu = cpu;
        emit videoStatsChanged();
    }

    static HostLayout *hostLayout()
    {
        static auto *layout = new HostLayout(qApp);
        return layout;
    }

    void syncInputFocus()
    {
        if (!m_machine)
            return;
        const bool focused = hasActiveFocus() && isVisible() && window() && window()->isActive();
        m_machine->setInputFocus(focused);
        if (focused && m_machine->running()) {
            m_pendingAlphabet = true;
            syncHostAlphabet();
        }
    }

    void syncHostAlphabet()
    {
        if (m_pendingAlphabet && m_machine && m_machine->running() && hasActiveFocus() && window()->isActive())
            m_pendingAlphabet = !msxHostAlphabet(m_machine->handle(), hostLayout()->alphabet(), hostLayout()->authoritative());
    }

    void newFrame()
    {
        syncHostAlphabet();
        m_machine->poll();
        if (!m_machine->running() || !isVisible())
            return;
        if (window()) {
            const auto ratio = window()->devicePixelRatio();
            const QSize viewport(qCeil(width() * ratio), qCeil(height() * ratio));
            if (viewport != m_testCardViewport) {
                m_testCardViewport = viewport;
                msxSetTestCardViewport(m_machine->handle(), viewport.width(), viewport.height());
            }
        }
        sampleVideoStats();
        if (m_mouse.active())
            m_mouse.sample(mouseAnchor());
        auto meta = m_frame;
        const int frameReady = msxReadFrame(m_machine->handle(), &meta, nullptr, 0, 0, 0);
        m_machine->setKeyboardIndicators(meta.keyboard_indicators);
        if (!frameReady)
            return;
        // The scene graph may still be reading the last image. Reuse an
        // unshared buffer and leave the frame pending if both are in use.
        const QSize size(meta.width, meta.height);
        const auto &current = m_images[m_imageIndex].image;
        const int index = current.isDetached() && current.size() == size ? m_imageIndex : 1 - m_imageIndex;
        auto &buffer = m_images[index];
        auto &image = buffer.image;
        if (!image.isNull() && !image.isDetached())
            return;
        if (image.size() != size) {
            image = QImage(size, QImage::Format_RGBA8888);
            buffer.instance = buffer.generation = 0;
        }
        if (msxReadFrame(m_machine->handle(), &meta, image.bits(), size_t(image.sizeInBytes()),
                         buffer.instance, buffer.generation) != 1)
            return;
        buffer.instance = meta.instance;
        buffer.generation = meta.generation;
        const QRect damage(meta.damage_x, meta.damage_y, meta.damage_width, meta.damage_height);
        m_damage = m_frame.instance == meta.instance ? m_damage.united(damage) : damage;
        m_imageIndex = index;
        m_frame = meta;
        m_machine->setDisplayedVideoSource(meta.v9990 != 0);
        update();
    }

    Machine *m_machine = nullptr;
    QTimer m_frameTimer;
    QSize m_testCardViewport;
    QMetaObject::Connection m_windowActivation;
    QMetaObject::Connection m_windowPresentation;
    std::shared_ptr<GuestPresentation> m_presentation = std::make_shared<GuestPresentation>();
    QElapsedTimer m_videoStatsTime;
    QVariantMap m_videoStats;
    qint64 m_lastProcessCpu = -1;
    bool m_pendingAlphabet = false;
    PointerCapture m_mouse;
    quint32 m_releaseKey = 0;
    bool m_capturePress = false;
    bool m_captureFailed = false;
    MSXFrame m_frame{};
    QRect m_damage;
    struct FrameImage {
        QImage image;
        uint64_t instance = 0, generation = 0;
    };
    std::array<FrameImage, 2> m_images;
    int m_imageIndex = 0;
};

int main(int argc, char **argv)
{
    if (argc == 2 && (!std::strcmp(argv[1], "--help") || !std::strcmp(argv[1], "-h"))) {
        std::puts("Usage: vsxnova-qt [MSX machine options]\n"
                  "Open the machine manager with no arguments.");
        return 0;
    }
    // Qt registers the desktop ID with the host portal during platform setup.
    QGuiApplication::setDesktopFileName("info.one-one.vsxnova-qt");
    QApplication app(argc, argv);
    app.setApplicationName("VSXNova");
    app.setOrganizationName("VSXNova");
    auto config = QDir(QStandardPaths::writableLocation(QStandardPaths::AppConfigLocation)).filePath("settings.json").toUtf8();
    const QDir data(QDir(QStandardPaths::writableLocation(QStandardPaths::GenericDataLocation)).filePath("VSXNova"));
    auto machines = data.filePath("Machines").toUtf8();
    auto roms = data.filePath("ROM").toUtf8();
    auto locale = QLocale::system().name().section('_', 0, 0).toUtf8();
    char *failure = nullptr;
    const auto handle = msxOpenDesktop(config.data(), machines.data(), roms.data(), locale.data(), argc - 1, argv + 1, &failure);
    if (!handle) {
        std::fprintf(stderr, "vsxnova-qt: %s\n", failure ? failure : "could not open machine profiles");
        std::free(failure);
        return 1;
    }
    qmlRegisterUncreatableType<Machine>("VSXNova", 1, 0, "Machine", "VSXNova owns the machine");
    qmlRegisterType<GuestDisplay>("VSXNova", 1, 0, "GuestDisplay");
    qmlRegisterType<ShortcutRecorder>("VSXNova", 1, 0, "ShortcutRecorder");
    auto engine = std::make_unique<QQmlApplicationEngine>();
    Desktop desktop(handle, *engine);
    desktop.loadLanguage(desktop.desktop("settings", "", "", "").value("Language").toString());
    engine->addImageProvider("machine-preview", new MachinePreview(desktop));
    engine->rootContext()->setContextProperty("desktop", &desktop);
    engine->load(QUrl(QStringLiteral("qrc:/Main.qml")));
    int result = 1;
    if (!engine->rootObjects().isEmpty()) {
        QVariant launched;
        if (argc == 1 || (QMetaObject::invokeMethod(engine->rootObjects().constFirst(), "launchSession",
                                                   Q_RETURN_ARG(QVariant, launched),
                                                   Q_ARG(QVariant, QString()), Q_ARG(QVariant, true)) &&
                          launched.toBool())) {
            result = app.exec();
        } else {
            std::fprintf(stderr, "vsxnova-qt: %s\n", qPrintable(desktop.notice()));
        }
    }
    engine.reset();
    return result;
}

#include "main.moc"
