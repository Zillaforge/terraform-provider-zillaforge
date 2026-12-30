# Import an existing project network by its UUID.
# Note: Importing the project's default network is not supported because
# projects cannot modify or delete it; use data.zillaforge_networks instead.
terraform import zillaforge_network.basic 12345678-1234-4123-8123-123456789abc
