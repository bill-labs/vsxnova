#pragma once

#include <QObject>

struct _XDisplay;
class QSocketNotifier;

class HostLayout : public QObject
{
    Q_OBJECT

public:
    explicit HostLayout(QObject *parent);
    ~HostLayout() override;
    int alphabet() const { return m_alphabet; }
    bool authoritative() const { return m_display != nullptr; }

signals:
    void alphabetChanged(int alphabet);

private:
    void setAlphabet(int alphabet);
    void readXkb();
    int m_alphabet = 0;
    int m_xkbEvent = 0;
    _XDisplay *m_display = nullptr;
    QSocketNotifier *m_socket = nullptr;
};
