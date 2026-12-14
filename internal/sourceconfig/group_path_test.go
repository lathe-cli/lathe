package sourceconfig

import "testing"

func TestGroupPathPolicies(t *testing.T) {
	for _, group := range []string{"iam/roles", "compute/instances/disks", "Users"} {
		if err := validateOpenAPI3Policy(&OpenAPI3Config{TagGroups: map[string]string{"Tag": group}}); err != nil {
			t.Fatal(err)
		}
		if err := validateGraphQLPolicy(&GraphQLConfig{Expose: &GraphQLExpose{Queries: []string{"users"}}, Groups: []GraphQLGroupPolicy{{Group: group, Match: []string{"users"}}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, group := range []string{"/iam", "iam/", "iam//roles", "iam/.", "iam/..", "iam/-roles", "iam/a b", "iam/a?", ".", "..", ".. foo", "-evil foo"} {
		if err := validateOpenAPI3Policy(&OpenAPI3Config{TagGroups: map[string]string{"Tag": group}}); err == nil {
			t.Errorf("OpenAPI accepted %q", group)
		}
		if err := validateGraphQLPolicy(&GraphQLConfig{Expose: &GraphQLExpose{Queries: []string{"users"}}, Groups: []GraphQLGroupPolicy{{Group: group, Match: []string{"users"}}}}); err == nil {
			t.Errorf("GraphQL accepted %q", group)
		}
	}
}

func TestLegacyGraphQLGroupNames(t *testing.T) {
	for _, group := range []string{"Café", "v1:users", "用户", "compute disks"} {
		if err := validateGraphQLPolicy(&GraphQLConfig{Expose: &GraphQLExpose{Queries: []string{"users"}}, Groups: []GraphQLGroupPolicy{{Group: group, Match: []string{"users"}}}}); err != nil {
			t.Fatal(err)
		}
	}
}
