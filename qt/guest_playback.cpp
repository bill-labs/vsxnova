#include "guest_playback.h"
#include "libvsxnova-qt.h"

#include <QIODevice>

#include <utility>

class GuestAudio final : public QIODevice
{
public:
    GuestAudio(uintptr_t handle, const QAudioFormat &format)
        : m_handle(handle), m_frameBytes(format.bytesPerFrame()),
          m_signed16(format.sampleFormat() == QAudioFormat::Int16) { open(ReadOnly | Unbuffered); }

    bool isSequential() const override { return true; }
    qint64 bytesAvailable() const override
    {
        return qint64(msxAudioQueued(m_handle)) * m_frameBytes + QIODevice::bytesAvailable();
    }

    void notifyReady()
    {
        if (bytesAvailable() >= m_frameBytes)
            emit readyRead();
    }

protected:
    qint64 readData(char *data, qint64 length) override
    {
        const int frames = msxAudio(m_handle, data, int(length / m_frameBytes), m_signed16);
        return qint64(frames) * m_frameBytes;
    }
    qint64 writeData(const char *, qint64) override { return -1; }

private:
    const uintptr_t m_handle;
    const int m_frameBytes;
    const bool m_signed16;
};

GuestPlayback::GuestPlayback(uintptr_t handle, const QAudioDevice &device, const QAudioFormat &format, int sinkFrames)
    : m_handle(handle), m_device(device), m_format(format), m_sinkFrames(sinkFrames), m_timer(this)
{
    m_timer.setTimerType(Qt::PreciseTimer);
    m_timer.setInterval(5);
    connect(&m_timer, &QTimer::timeout, this, &GuestPlayback::tick);
}

GuestPlayback::~GuestPlayback()
{
    if (m_sink)
        m_sink->reset();
}

void GuestPlayback::reset(quint64 revision, bool playing)
{
    m_revision = revision;
    m_timer.stop();
    m_started = m_active = m_available = false;
    if (m_sink) {
        m_sink->reset();
    } else if (playing) {
        m_pcm = std::make_unique<GuestAudio>(m_handle, m_format);
        m_sink = std::make_unique<QAudioSink>(m_device, m_format);
        m_sink->setBufferSize(qsizetype(m_sinkFrames) * m_format.bytesPerFrame());
        connect(m_sink.get(), &QAudioSink::stateChanged, this, [this](QAudio::State state) {
            if (state == QAudio::ActiveState) {
                m_active = true;
            } else if (state == QAudio::IdleState && m_active) {
                msxAudioIdle(m_handle);
                m_active = false;
            }
        });
    }
    if (playing)
        m_timer.start();
}

void GuestPlayback::tick()
{
    const bool starting = !m_started;
    if (starting) {
        if (!msxAudioReady(m_handle))
            return;
        m_started = true;
        m_sink->start(m_pcm.get());
    }
    const auto error = m_sink->error();
    if (error == QAudio::OpenError || error == QAudio::IOError || error == QAudio::FatalError) {
        m_timer.stop();
        emit failed(m_revision);
        return;
    }
    if (starting)
        msxAudioSinkStarted(m_handle, m_sink->bufferSize() / m_format.bytesPerFrame());
    const bool available = m_sink->state() != QAudio::StoppedState;
    if (std::exchange(m_available, available) != available)
        emit availabilityChanged(m_revision, available);
    m_pcm->notifyReady();
}
