// Command template-go is a minimal example program.
package main

import (
	"fmt"

	"github.com/napolitain/template-go/internal/greet"
	"github.com/napolitain/template-go/internal/security"
)

func main() {
	security.Apply()
	fmt.Println(greet.Hello("world"))
}
