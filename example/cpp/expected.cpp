#include <iostream>
#include <mutex>

#define STEP 1

int main() {
    std::mutex m;
    int total = 0;
    {
        std::lock_guard astrules_lock_(m);
        total = total + STEP;
        std::cout << total;
    }
    return 0;
}
