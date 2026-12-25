#pragma once
#include <QWidget>

class Window : public QWidget {
	Q_OBJECT

public:
	Window();

protected:
	void paintEvent(QPaintEvent *) override;

private slots:
	void click();

private:
	int clicks = 0;
};
