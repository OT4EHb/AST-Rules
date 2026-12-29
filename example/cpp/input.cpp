#include <iostream>
#include <mutex>

#define STEP 1

int main() {
    std::mutex m;
    int total = 0;
    synchronized (m) {
        total = total + STEP;
        std::cout << total;
    }
    return 0;
}
