#pragma once

#include <QAudioDevice>
#include <QAudioSink>
#include <QObject>
#include <QTimer>

#include <cstdint>
#include <memory>

class GuestAudio;

class GuestPlayback final : public QObject
{
    Q_OBJECT

public:
    GuestPlayback(uintptr_t handle, const QAudioDevice &device, const QAudioFormat &format, int sinkFrames);
    ~GuestPlayback() override;

    void reset(quint64 revision, bool playing);

signals:
    void availabilityChanged(quint64 revision, bool available);
    void failed(quint64 revision);

private:
    void tick();

    const uintptr_t m_handle;
    const QAudioDevice m_device;
    const QAudioFormat m_format;
    const int m_sinkFrames;
    QTimer m_timer;
    std::unique_ptr<GuestAudio> m_pcm;
    std::unique_ptr<QAudioSink> m_sink;
    quint64 m_revision = 0;
    bool m_started = false, m_active = false, m_available = false;
};
