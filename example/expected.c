#include <stdio.h>

struct Node {
    int visited;
    int n;
    struct Node **neighbors;
};

int main() {
    struct Node *graph = 0;
    if (graph == 0) {
        graph = 0;
    }

    {
        struct Node *queue_[64];
        int head_ = 0;
        int tail_ = 0;
        if (graph != 0) {
            graph->visited = 1;
            queue_[tail_] = graph;
            tail_ = tail_ + 1;
        }
        while (head_ < tail_) {
            struct Node *parent_ = queue_[head_];
            head_ = head_ + 1;
            int i_ = 0;
            while (i_ < parent_->n) {
                struct Node *node = parent_->neighbors[i_];
                if (node != 0) {
                    if (node->visited == 0) {
                        node->n = node->n + 1;
                        node->visited = 1;
                        queue_[tail_] = node;
                        tail_ = tail_ + 1;
                    }
                }
                i_ = i_ + 1;
            }
        }
    }

    return 0;
}
