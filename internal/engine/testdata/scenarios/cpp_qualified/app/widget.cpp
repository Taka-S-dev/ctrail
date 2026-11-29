class Widget {
public:
    int draw();
};

int Widget::draw()
{
    return ns::foo(1);
}

int main(void)
{
    Widget w;
    return w.draw();
}
