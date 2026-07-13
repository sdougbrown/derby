package platform

type Notification struct {
	Title string
	Body  string
}

type Notifier interface {
	Notify(Notification) error
}
