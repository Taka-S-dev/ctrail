// 同じ名前の関数が、名前空間・入れ子の名前空間・グローバルにある
namespace ns {
int foo(int x)
{
    return x + 1;
}

namespace inner {
int foo(void)
{
    return 2;
}
}
}

// want def ns::foo = lib/ns.cpp
// want def inner::foo = lib/ns.cpp
// want def ns::inner::foo = lib/ns.cpp
// want def ::foo = app/global.cpp
// want def Widget::draw = app/widget.cpp
// want callees Widget::draw = foo
// want callers ns::foo = draw
