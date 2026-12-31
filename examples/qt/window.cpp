#include "window.h"
#include <QPainter>
#include <QPushButton>
#include <QTimer>

Window::Window() {
	resize(640, 360);
	auto button = new QPushButton("Click me", this);
	button->move(20, 20);
	connect(button, &QPushButton::clicked, this, &Window::click);
	auto timer = new QTimer(this);
	connect(timer, &QTimer::timeout, this, qOverload<>(&QWidget::update));
	timer->start(16);
}

void Window::click() {
	clicks++;
}

void Window::paintEvent(QPaintEvent *) {
	QPainter painter(this);
	painter.fillRect(rect(), QColor(0x203040));
	painter.setPen(Qt::white);
	painter.drawText(20, 100, QString("%1 clicks").arg(clicks));
}
