/* path: 索引に無い端は探さずに答える、上限を超えた深さはそう言う */
int leaf(int x) { return x; }
int mid(int x) { return leaf(x); }
int top(int x) { return mid(x); }

// want path-searched top nosuch_name = 0
// want path-searched nosuch_a nosuch_b = 0
// want path-searched top leaf = searched
// want path-capped top leaf 12 = capped
// want path-capped top leaf 4 = -
