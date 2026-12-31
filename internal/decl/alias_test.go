package decl

import "testing"

func TestTemplate(t *testing.T) {
	for _, c := range []struct {
		text, want string
		standard   bool
	}{
		{"template <class T> using Own = std::unique_ptr<T>;", "template < class T > using Own = std :: unique_ptr < T >", true},
		{"template <typename T, typename A = std::allocator<T>>\nusing Own = ::std::vector<T, A>;", "template < typename T , typename A = std :: allocator < T > > using Own = :: std :: vector < T , A >", true},
		{"int x; template <class T, int N> using Own = std::array<const T *, N>; // more", "template < class T , int N > using Own = std :: array < const T * , N >", true},
		{"template <class T> using Own = T *;", "template < class T > using Own = T *", true},
		{"template <class T> using Own = Box<T>;", "template < class T > using Own = Box < T >", false},
		{"template <class T> using Own = my::std::vector<T>;", "template < class T > using Own = my :: std :: vector < T >", false},
		{"template <class T> using Own = std::array<T, SIZE>;", "template < class T > using Own = std :: array < T , SIZE >", false},
		{"template <class T, int N = SIZE> using Own = std::array<T, N>;", "template < class T , int N = SIZE > using Own = std :: array < T , N >", false},
		{"template <class T> using Own = typename T::type;", "template < class T > using Own = typename T :: type", false},
		{"#if A\ntemplate <class T> using Own = T;\n#else\ntemplate <class T> using Own = T *;\n#endif", "template < class T > using Own = T ; template < class T > using Own = T *", false},
		{"template <class T> void f() {}\nusing Own = int;", "", false},
		{"template <class T> using Own = T;\nvoid f() { using Own = int; }", "", false},
		{"template <class T> using Own = T;\nvoid f() { typedef int Own[2]; }", "", false},
		{"template <class T> using Own = T;\n#define Own int", "", false},
		{"namespace a { using b::Own; }", "", false},
	} {
		got := view(c.text, "int other;").Template("Own")
		if got != c.want || Standard(got) != c.standard {
			t.Errorf("%s: %q, %v", c.text, got, Standard(got))
		}
	}
	old, new := view("template <class T> using A = T; template <class T> using B = T;"), view("using A = int; int x; template <class T> using B = T;")
	if got := list(Restated(old, new)); got != "A" {
		t.Errorf("another meaning: %q", got)
	}
}
